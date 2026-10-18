package com.greynote.app.vm

import android.app.Application
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import com.greynote.app.Graph
import com.greynote.app.api.ApiClient
import com.greynote.app.api.model.LoginRequest
import com.greynote.app.data.Prefs
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class AuthState(
    val checking: Boolean = true,
    val isAuthenticated: Boolean = false,
    val email: String = "",
    val isAdmin: Boolean = false,
    val loading: Boolean = false,
    val error: String? = null,
    val loggedOut: Boolean = false,
    /**
     * Signed in, but the server could not be reached to confirm it. The notes
     * on the device are still readable and editable; what is not known is
     * whether the session is still good, and admin-only screens stay hidden
     * until it can be asked again.
     */
    val offline: Boolean = false,
)

/**
 * What an attempt to confirm the session concluded.
 *
 * Kept as a value rather than branches inside the view model because the
 * distinction it draws is the whole point: a refusal and an unreachable server
 * are not the same answer, and treating them alike is what sent a signed-in
 * user with a pocketful of notes to a sign-in screen the moment they walked
 * out of Wi-Fi range.
 */
sealed interface SessionProbe {
    data class SignedIn(val email: String, val isAdmin: Boolean) : SessionProbe
    data object SignedOut : SessionProbe
    /** Could not ask. A session is stored, so carry on with what is on disk. */
    data class Unreachable(val email: String) : SessionProbe
}

/**
 * Reads the outcome of a `/api/me` call.
 *
 * @param status  the HTTP status, or null when the request never completed
 * @param email   the address the server named, when it answered
 * @param isAdmin likewise
 * @param hasStoredSession whether a session cookie for this server is on hand
 * @param rememberedEmail  the account the last successful check named
 */
fun sessionProbe(
    status: Int?,
    email: String?,
    isAdmin: Boolean,
    hasStoredSession: Boolean,
    rememberedEmail: String,
): SessionProbe = when {
    status == null -> if (hasStoredSession) SessionProbe.Unreachable(rememberedEmail) else SessionProbe.SignedOut
    status in 200..299 && !email.isNullOrBlank() -> SessionProbe.SignedIn(email, isAdmin)
    // The server answered and would not have us: that is a real sign-out, and
    // the stored cookie is worthless whatever it says.
    else -> SessionProbe.SignedOut
}

class AuthViewModel(app: Application) : AndroidViewModel(app) {
    private val prefs = Prefs(app)
    private val _state = MutableStateFlow(AuthState())
    val state: StateFlow<AuthState> = _state.asStateFlow()

    val serverUrl: String get() = prefs.serverUrl

    init {
        checkAuth()
    }

    /** Re-asks the server who we are. Called after the server address changes. */
    fun refreshAuth() = checkAuth()

    private fun checkAuth() {
        viewModelScope.launch {
            ApiClient.setBaseUrl(prefs.serverUrl)

            var status: Int? = null
            var me: com.greynote.app.api.model.MeResponse? = null
            try {
                val res = ApiClient.api.me()
                status = res.code()
                me = res.body()
            } catch (_: Exception) {
                // Left as null: the request never reached the server.
            }

            when (val probe = sessionProbe(
                status = status,
                email = me?.email,
                isAdmin = me?.isAdmin ?: false,
                hasStoredSession = ApiClient.hasStoredSession(),
                rememberedEmail = prefs.lastEmail,
            )) {
                is SessionProbe.SignedIn -> {
                    prefs.lastEmail = probe.email
                    _state.update {
                        it.copy(
                            checking = false, isAuthenticated = true, offline = false,
                            email = probe.email, isAdmin = probe.isAdmin,
                        )
                    }
                }
                is SessionProbe.Unreachable -> _state.update {
                    it.copy(
                        checking = false, isAuthenticated = true, offline = true,
                        email = probe.email, isAdmin = false,
                    )
                }
                SessionProbe.SignedOut -> {
                    prefs.lastEmail = ""
                    _state.update { it.copy(checking = false, isAuthenticated = false, offline = false) }
                }
            }
        }
    }

    fun login(email: String, password: String) {
        viewModelScope.launch {
            _state.update { it.copy(loading = true, error = null) }
            try {
                val res = ApiClient.api.login(LoginRequest(email.trim().lowercase(), password))
                if (res.isSuccessful) {
                    val me = ApiClient.api.me().body()
                    // Fill the offline cache straight away so the list is not
                    // empty on a fresh sign-in.
                    Graph.repository.sync()
                    prefs.lastEmail = me?.email ?: email
                    _state.update {
                        it.copy(
                            loading = false,
                            isAuthenticated = true,
                            offline = false,
                            email = me?.email ?: email,
                            isAdmin = me?.isAdmin ?: false,
                        )
                    }
                } else {
                    _state.update { it.copy(loading = false, error = signInError(res)) }
                }
            } catch (e: Exception) {
                _state.update { it.copy(loading = false, error = friendlyNetworkError(e.message)) }
            }
        }
    }

    fun logout() {
        viewModelScope.launch {
            runCatching { ApiClient.api.logout() }
            ApiClient.clearSession()
            // The cached notes belong to the account that filled them.
            runCatching { Graph.repository.clearCache() }
            prefs.lastEmail = ""
            _state.update { it.copy(isAuthenticated = false, offline = false, email = "", loggedOut = true) }
        }
    }

    fun saveServerUrl(url: String) {
        val next = normalizeServerUrl(url)
        if (next.isEmpty()) {
            _state.update { it.copy(error = "The server URL cannot be empty") }
            return
        }
        if (next == normalizeServerUrl(prefs.serverUrl)) {
            ApiClient.setBaseUrl(next)
            return
        }

        viewModelScope.launch {
            val pending = runCatching { Graph.repository.pendingCount() }.getOrDefault(0)
            if (pending > 0) {
                _state.update { it.copy(error = unsyncedServerChangeMessage(pending)) }
                return@launch
            }
            switchServer(next)
            checkAuth()
        }
    }

    /**
     * Points the app at a different server and drops what the last one left
     * behind.
     *
     * The cached notes are that server's content, and their ids are its ids: a
     * note kept across the switch would not only show someone else's library,
     * it would carry an id the new server may have given to a different note
     * entirely, so the next edit would land on that one.
     */
    private suspend fun switchServer(url: String) {
        prefs.serverUrl = url
        ApiClient.setBaseUrl(url)
        runCatching { Graph.repository.clearCache() }
        prefs.lastSyncAt = ""
        prefs.lastEmail = ""
        _state.update {
            it.copy(isAuthenticated = false, offline = false, email = "", isAdmin = false, error = null)
        }
    }

    fun clearError() = _state.update { it.copy(error = null) }
}

/**
 * What to tell someone whose sign-in was refused.
 *
 * A refusal is not always a wrong password: after too many failed attempts the
 * server answers 429 and will keep doing so until the window passes. Reporting
 * that as "Invalid credentials" sends the user back to type it again, which is
 * the one thing that cannot help — and looks like the right password being
 * rejected.
 */
/**
 * Canonical form of a server address, for storing and for telling whether it
 * actually changed. Without it a trailing slash alone reads as a different
 * server and would throw the cache away for nothing.
 */
fun normalizeServerUrl(raw: String?): String = raw?.trim().orEmpty().trimEnd('/')

/**
 * Turns a transport failure into something worth showing a person.
 *
 * OkHttp's own text is an exception message — "Failed to connect to
 * /192.168.1.5:38080", leading slash and all, or a bare host name for a DNS
 * miss. It names the machinery rather than the situation, and the leading
 * slash reads like a typo in the address the user just entered.
 */
fun friendlyNetworkError(raw: String?): String {
    val text = raw.orEmpty()
    return when {
        text.contains("Unable to resolve host", true) ||
            text.contains("UnknownHost", true) -> "That server address could not be found"
        text.contains("Failed to connect", true) ||
            text.contains("ConnectException", true) ||
            text.contains("ECONNREFUSED", true) -> "The server could not be reached — is it running, and is this device on the same network?"
        text.contains("timeout", true) || text.contains("timed out", true) ->
            "The server did not respond in time"
        text.contains("CertPathValidator", true) || text.contains("SSLHandshake", true) ->
            "The server's certificate was refused"
        text.isBlank() -> "This needs a connection"
        else -> text
    }
}

/**
 * Why a server change was refused.
 *
 * Switching would clear the cache, and these changes live nowhere else — the
 * old server never received them. Sign-out is named because it is the way out
 * when the old server is gone for good and syncing is no longer possible.
 */
fun unsyncedServerChangeMessage(pending: Int): String {
    val changes = if (pending == 1) "1 change has" else "$pending changes have"
    return "$changes not reached the current server yet. Sync first, " +
        "or sign out to discard them, then change the server."
}

fun signInError(res: retrofit2.Response<*>): String = when (res.code()) {
    429 -> serverMessage(res) ?: "Too many failed attempts — wait a few minutes and try again"
    else -> "Invalid credentials"
}
