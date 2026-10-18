package com.greynote.app.vm

import android.app.Application
import androidx.test.core.app.ApplicationProvider
import com.greynote.app.Graph
import com.greynote.app.api.ApiClient
import com.greynote.app.data.Prefs
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.setMain
import kotlinx.coroutines.withTimeout
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner

/**
 * The wiring around [sessionProbe], rather than the decision it makes.
 *
 * ClientHelpersTest already pins down what the probe concludes from a status
 * code. What could only be checked by hand until now is everything around it:
 * that `checkAuth` really does send a refusal and an unreachable server to
 * different places, that the cookie jar and the remembered account hold up
 * across a real HTTP stack, and that signing out or changing servers leaves
 * nothing of the old account behind.
 *
 * The fake server is shut down when a test wants the device to lose sight of
 * it — the same thing walking out of Wi-Fi range does, and the situation that
 * sent a signed-in user with a full database to a sign-in screen they had no
 * way to complete.
 */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AuthViewModelSessionTest {

    private lateinit var app: Application
    private lateinit var prefs: Prefs
    private lateinit var server: MockWebServer

    /** Set by tests that want `/api/me` to answer something other than the truth. */
    private var meRoute: (() -> MockResponse)? = null

    private val servers = mutableListOf<MockWebServer>()

    @Before
    fun setUp() {
        // checkAuth runs on viewModelScope. Unconfined keeps it on the calling
        // thread up to the HTTP call and resumes it wherever OkHttp finishes,
        // so the tests wait on real time rather than on a virtual clock that
        // would race past a request still in flight.
        Dispatchers.setMain(Dispatchers.Unconfined)

        app = ApplicationProvider.getApplicationContext()
        Graph.init(app)
        ApiClient.init(app)

        server = newServer()
        prefs = Prefs(app)
        prefs.serverUrl = server.url("/").toString().trimEnd('/')
        pointClientAt(prefs.serverUrl)
    }

    @After
    fun tearDown() {
        servers.forEach { runCatching { it.shutdown() } }
        ApiClient.clearSession()
        Graph.resetData()
        Dispatchers.resetMain()
    }

    private fun newServer(answer: (RecordedRequest) -> MockResponse = ::route): MockWebServer {
        val fake = MockWebServer()
        fake.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest) = answer(request)
        }
        fake.start()
        servers += fake
        return fake
    }

    // ApiClient is a singleton that outlives a single test, and it only rebuilds
    // its Retrofit client when the base URL actually changes. Passing through a
    // throwaway address forces the rebuild, so the client picks up this test's
    // cookie jar even if the server happened to land on the previous port.
    private fun pointClientAt(url: String) {
        ApiClient.setBaseUrl("http://unused.invalid")
        ApiClient.setBaseUrl(url)
    }

    private fun route(request: RecordedRequest): MockResponse {
        val path = request.path.orEmpty()
        return when {
            path.startsWith("/api/login") -> MockResponse().setResponseCode(204)
                .setHeader("Set-Cookie", "session=test-token; Path=/; Max-Age=3600")
            path.startsWith("/api/logout") -> MockResponse().setResponseCode(204)
            path.startsWith("/api/me") -> meRoute?.invoke() ?: whoIs(request)
            // Signing in fills the offline cache before it reports success.
            path.startsWith("/api/notes") -> json("[]").setHeader("X-Total-Count", "0")
            else -> MockResponse().setResponseCode(404)
        }
    }

    /** Answers `/api/me` the way the real server does: only for a request that carries the session. */
    private fun whoIs(request: RecordedRequest): MockResponse =
        if (request.getHeader("Cookie").orEmpty().contains("session=")) {
            json("""{"userId":1,"email":"me@example.com","isAdmin":true}""")
        } else {
            MockResponse().setResponseCode(401)
        }

    private fun json(body: String) = MockResponse()
        .setResponseCode(200)
        .setHeader("Content-Type", "application/json")
        .setBody(body)

    /** Signs in for real, so the cookie jar and the remembered account are filled the way the app fills them. */
    private fun signIn(): AuthViewModel {
        val vm = AuthViewModel(app)
        assertFalse("nothing is stored yet", vm.settled().isAuthenticated)

        vm.login("Me@Example.com", "letmein")

        val state = vm.await("a completed sign-in") { it.isAuthenticated && !it.loading }
        assertEquals("me@example.com", state.email)
        assertTrue("a sign-in should leave a session cookie", ApiClient.hasStoredSession())
        return vm
    }

    /** The opening `checkAuth` finishes off the test thread; this waits it out. */
    private fun AuthViewModel.settled(): AuthState = await("the opening session check") { !it.checking }

    private fun AuthViewModel.await(what: String, predicate: (AuthState) -> Boolean): AuthState = runBlocking {
        try {
            withTimeout(10_000) { state.first(predicate) }
        } catch (e: Exception) {
            fail("timed out waiting for $what; last state was ${state.value}")
            throw e
        }
    }

    /** For the parts that land in storage rather than in the state flow. */
    private fun waitFor(what: String, check: () -> Boolean) {
        val deadline = System.currentTimeMillis() + 10_000
        while (System.currentTimeMillis() < deadline) {
            if (check()) return
            Thread.sleep(10)
        }
        fail("timed out waiting for $what")
    }

    // ---- what checkAuth concludes -----------------------------------------

    /**
     * The bug the device round found, end to end: a stored session, a full
     * database and no way to reach the server is not a sign-out.
     */
    @Test
    fun `a server that cannot be reached with a session stored keeps the user in, offline`() {
        signIn()
        server.shutdown()

        val state = AuthViewModel(app).settled()

        assertTrue("the user stays signed in", state.isAuthenticated)
        assertTrue("and is told the server is out of reach", state.offline)
        assertEquals("me@example.com", state.email)
        // Nothing confirmed the account is still an admin, so admin-only screens stay away.
        assertFalse(state.isAdmin)
        assertEquals("me@example.com", prefs.lastEmail)
    }

    @Test
    fun `a server that refuses the session is a real sign-out, cookie or not`() {
        signIn()
        meRoute = { MockResponse().setResponseCode(401) }

        val state = AuthViewModel(app).settled()

        assertFalse(state.isAuthenticated)
        assertFalse("a refusal is not an outage", state.offline)
        assertEquals("the remembered account goes with the session", "", prefs.lastEmail)
    }

    @Test
    fun `an unreachable server with nothing stored is a sign-out, not an offline session`() {
        // Never signed in on this device: there is no session to carry on with.
        server.shutdown()

        val state = AuthViewModel(app).settled()

        assertFalse(state.isAuthenticated)
        assertFalse(state.offline)
        assertEquals("", state.email)
    }

    /** What NotesScreen asks for once a sync gets through: the banner has to be able to clear. */
    @Test
    fun `a server that answers again clears the offline state`() {
        signIn()
        server.shutdown()
        val vm = AuthViewModel(app)
        assertTrue(vm.settled().offline)

        // Back on the network: a fresh server on the same host, so the stored
        // cookie still belongs to it.
        server = newServer()
        prefs.serverUrl = server.url("/").toString().trimEnd('/')
        pointClientAt(prefs.serverUrl)
        vm.refreshAuth()

        val state = vm.await("the offline banner to clear") { !it.offline }
        assertTrue(state.isAuthenticated)
        assertTrue("the admin flag comes back with the answer", state.isAdmin)
    }

    // ---- the remembered account -------------------------------------------

    @Test
    fun `a successful sign-in remembers the account`() {
        signIn()

        assertEquals("me@example.com", prefs.lastEmail)
    }

    @Test
    fun `signing out forgets the account and the session`() {
        val vm = signIn()

        vm.logout()

        vm.await("the sign-out") { it.loggedOut }
        waitFor("the remembered account to be cleared") { prefs.lastEmail.isEmpty() }
        assertFalse(ApiClient.hasStoredSession())

        // And a restart with no network must not name an account that is gone.
        server.shutdown()
        val state = AuthViewModel(app).settled()
        assertFalse(state.isAuthenticated)
        assertFalse(state.offline)
        assertEquals("", state.email)
    }

    @Test
    fun `changing the server forgets the account the old one named`() {
        val vm = signIn()
        // A different server, which has never heard of this session. (The cookie
        // jar would still hand the old cookie to another port on the same host,
        // so the new server has to be the one to say no.)
        val elsewhere = newServer { MockResponse().setResponseCode(401) }.url("/").toString().trimEnd('/')
        assertNotEquals(normalizeServerUrl(prefs.serverUrl), elsewhere)

        vm.saveServerUrl(elsewhere)

        waitFor("the server to change") { normalizeServerUrl(prefs.serverUrl) == elsewhere }
        waitFor("the remembered account to be cleared") { prefs.lastEmail.isEmpty() }
        val state = vm.await("the signed-out state") { !it.isAuthenticated && !it.checking }
        assertFalse("the old account must not come back as an offline session", state.offline)
        assertEquals("", state.email)
    }
}
