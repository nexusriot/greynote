package com.greynote.app.vm

import androidx.room.Room
import androidx.test.core.app.ApplicationProvider
import com.greynote.app.Graph
import com.greynote.app.api.ApiService
import com.greynote.app.data.NotesRepository
import com.greynote.app.data.db.GreyNoteDatabase
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.setMain
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import retrofit2.Retrofit
import retrofit2.converter.gson.GsonConverterFactory

/**
 * [NotesStatus.reachedServer] — the signal the offline banner waits on.
 *
 * It exists because the status message cannot do the job: a sync with nothing
 * to push produces no message at all, and that is precisely the sync someone
 * who has just walked back into range is most likely to get. A counter that
 * only moved when there was something to say would leave the banner up until
 * the next cold start.
 */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class NotesViewModelSyncTest {

    private lateinit var db: GreyNoteDatabase
    private lateinit var server: MockWebServer
    private lateinit var repo: NotesRepository

    private var routes: (RecordedRequest) -> MockResponse = { reachable(it) }

    @Before
    fun setUp() {
        // The view model syncs from its own init on viewModelScope.
        Dispatchers.setMain(Dispatchers.Unconfined)

        val app = ApplicationProvider.getApplicationContext<android.app.Application>()
        // sync() stamps Graph.prefs on the way out.
        Graph.init(app)

        db = Room.inMemoryDatabaseBuilder(app, GreyNoteDatabase::class.java)
            .allowMainThreadQueries()
            .build()

        server = MockWebServer()
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest) = routes(request)
        }
        server.start()

        val api = Retrofit.Builder()
            .baseUrl(server.url("/"))
            .addConverterFactory(GsonConverterFactory.create())
            .build()
            .create(ApiService::class.java)

        var clock = 0
        repo = NotesRepository(db.noteDao(), { api }) { "2026-01-01T00:00:0${clock++}.000Z" }
    }

    @After
    fun tearDown() {
        runCatching { server.shutdown() }
        db.close()
        Dispatchers.resetMain()
    }

    private fun json(body: String) = MockResponse()
        .setResponseCode(200)
        .setHeader("Content-Type", "application/json")
        .setBody(body)

    /** A server with an empty library that accepts whatever is pushed at it. */
    private fun reachable(request: RecordedRequest): MockResponse {
        val path = request.path.orEmpty()
        return when {
            request.method == "GET" && path.startsWith("/api/notes") ->
                json("[]").setHeader("X-Total-Count", "0")
            request.method == "POST" && path == "/api/notes" -> json("""{"id":42}""")
            else -> MockResponse().setResponseCode(404)
        }
    }

    private fun unreachable(): MockResponse = MockResponse().setResponseCode(503)

    private fun waitFor(what: String, check: () -> Boolean) {
        val deadline = System.currentTimeMillis() + 10_000
        while (System.currentTimeMillis() < deadline) {
            if (check()) return
            Thread.sleep(10)
        }
        fail("timed out waiting for $what")
    }

    private fun NotesViewModel.settled(): NotesStatus {
        waitFor("a sync to finish") { !status.value.syncing }
        return status.value
    }

    @Test
    fun `a sync with nothing to push still reports that it reached the server`() {
        val vm = NotesViewModel(repo)

        val status = vm.settled()

        assertEquals(1, status.reachedServer)
        assertNull("there was nothing to say about this sync", status.message)
        assertNull(status.error)
    }

    @Test
    fun `every sync that gets through counts`() {
        val vm = NotesViewModel(repo)
        vm.settled()

        vm.sync()

        waitFor("the second sync") { vm.status.value.reachedServer == 2 }
    }

    @Test
    fun `a sync that could not reach the server does not count`() {
        routes = { unreachable() }

        val status = NotesViewModel(repo).settled()

        assertEquals(0, status.reachedServer)
        assertNotNull("and the failure is reported", status.error)
    }

    /**
     * The reconnect the banner is waiting for: the first sync fails, the next
     * one gets through with nothing to push, and the counter moves anyway.
     */
    @Test
    fun `the counter moves when the server comes back, empty-handed sync and all`() {
        routes = { unreachable() }
        val vm = NotesViewModel(repo)
        assertEquals(0, vm.settled().reachedServer)

        routes = { reachable(it) }
        vm.sync()

        waitFor("the sync that got through") { vm.status.value.reachedServer == 1 }
        assertNull(vm.status.value.error)
        assertNull("still nothing to report, which is the whole point", vm.status.value.message)
    }

    @Test
    fun `a sync that pushed something counts as well`() {
        val vm = NotesViewModel(repo)
        vm.settled()
        runBlocking { repo.create(title = "Draft", content = "written offline") }

        vm.sync()

        waitFor("the upload") { vm.status.value.reachedServer == 2 }
        assertEquals("Uploaded 1 change(s)", vm.status.value.message)
    }
}
