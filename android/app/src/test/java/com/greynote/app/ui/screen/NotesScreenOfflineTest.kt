package com.greynote.app.ui.screen

import android.app.Application
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.room.Room
import androidx.test.core.app.ApplicationProvider
import com.greynote.app.Graph
import com.greynote.app.api.ApiClient
import com.greynote.app.api.ApiService
import com.greynote.app.data.NotesRepository
import com.greynote.app.data.Prefs
import com.greynote.app.data.db.GreyNoteDatabase
import com.greynote.app.ui.theme.GreyNoteTheme
import com.greynote.app.vm.AuthState
import com.greynote.app.vm.AuthViewModel
import com.greynote.app.vm.NotesViewModel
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
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import retrofit2.Retrofit
import retrofit2.converter.gson.GsonConverterFactory

/**
 * That the offline banner actually appears — the last piece of the offline
 * session that had only ever been checked by driving a tablet by hand.
 *
 * The screen is rendered under Robolectric, with no emulator. The view models
 * are the real ones: the auth one is driven into the offline state the way the
 * device gets there, by signing in against a fake server and then taking that
 * server away.
 *
 * The notes come from a second fake server that stays up, so syncing is not
 * also failing in the background — this test is about what the screen does with
 * [AuthState.offline], and a failed sync would put a snackbar over it.
 */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class NotesScreenOfflineTest {

    @get:Rule
    val compose = createComposeRule()

    private lateinit var app: Application
    private lateinit var authServer: MockWebServer
    private lateinit var notesServer: MockWebServer
    private lateinit var db: GreyNoteDatabase
    private lateinit var notesVm: NotesViewModel

    @Before
    fun setUp() {
        Dispatchers.setMain(Dispatchers.Unconfined)

        app = ApplicationProvider.getApplicationContext()
        Graph.init(app)
        ApiClient.init(app)

        authServer = MockWebServer()
        authServer.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest) = account(request)
        }
        authServer.start()

        notesServer = MockWebServer()
        notesServer.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest) =
                json("[]").setHeader("X-Total-Count", "0")
        }
        notesServer.start()

        Prefs(app).serverUrl = authServer.url("/").toString().trimEnd('/')
        ApiClient.setBaseUrl("http://unused.invalid")
        ApiClient.setBaseUrl(Prefs(app).serverUrl)

        db = Room.inMemoryDatabaseBuilder(app, GreyNoteDatabase::class.java)
            .allowMainThreadQueries()
            .build()
        val notesApi = Retrofit.Builder()
            .baseUrl(notesServer.url("/"))
            .addConverterFactory(GsonConverterFactory.create())
            .build()
            .create(ApiService::class.java)
        notesVm = NotesViewModel(NotesRepository(db.noteDao(), { notesApi }))
    }

    @After
    fun tearDown() {
        runCatching { authServer.shutdown() }
        runCatching { notesServer.shutdown() }
        db.close()
        ApiClient.clearSession()
        Graph.resetData()
        Dispatchers.resetMain()
    }

    private fun json(body: String) = MockResponse()
        .setResponseCode(200)
        .setHeader("Content-Type", "application/json")
        .setBody(body)

    private fun account(request: RecordedRequest): MockResponse {
        val path = request.path.orEmpty()
        return when {
            path.startsWith("/api/login") -> MockResponse().setResponseCode(204)
                .setHeader("Set-Cookie", "session=test-token; Path=/; Max-Age=3600")
            path.startsWith("/api/me") ->
                if (request.getHeader("Cookie").orEmpty().contains("session=")) {
                    json("""{"userId":1,"email":"me@example.com","isAdmin":false}""")
                } else {
                    MockResponse().setResponseCode(401)
                }
            // The sign-in fills the offline cache through the shared ApiClient.
            path.startsWith("/api/notes") -> json("[]").setHeader("X-Total-Count", "0")
            else -> MockResponse().setResponseCode(404)
        }
    }

    private fun AuthViewModel.await(predicate: (AuthState) -> Boolean): AuthState = runBlocking {
        withTimeout(10_000) { state.first(predicate) }
    }

    /** A signed-in view model, settled, with the server either still there or gone. */
    private fun signedIn(thenLoseTheServer: Boolean): AuthViewModel {
        val vm = AuthViewModel(app)
        vm.await { !it.checking }
        vm.login("me@example.com", "letmein")
        vm.await { it.isAuthenticated && !it.loading }

        if (!thenLoseTheServer) return vm

        authServer.shutdown()
        val offline = AuthViewModel(app)
        offline.await { !it.checking }
        return offline
    }

    private fun render(authVm: AuthViewModel) {
        compose.setContent {
            GreyNoteTheme {
                NotesScreen(
                    onOpenNote = {},
                    onLogout = {},
                    onOpenTrash = {},
                    onOpenTags = {},
                    onOpenTemplates = {},
                    onOpenStats = {},
                    onOpenSettings = {},
                    notesVm = notesVm,
                    authVm = authVm,
                )
            }
        }
    }

    @Test
    fun `the offline banner names the remembered account`() {
        val authVm = signedIn(thenLoseTheServer = true)
        assertTrue("the fixture should have landed offline", authVm.state.value.offline)

        render(authVm)

        compose.onNodeWithText("Working offline as me@example.com", substring = true)
            .assertIsDisplayed()
    }

    @Test
    fun `a confirmed session shows no banner`() {
        val authVm = signedIn(thenLoseTheServer = false)
        assertFalse(authVm.state.value.offline)

        render(authVm)

        // The screen is up — otherwise "no banner" would pass on a blank screen.
        compose.onNodeWithText("GreyNote").assertIsDisplayed()
        compose.onAllNodesWithText("Working offline", substring = true).assertCountEquals(0)
    }
}
