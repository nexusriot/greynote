package com.greynote.app.vm

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.ResponseBody.Companion.toResponseBody
import org.junit.Test
import java.text.SimpleDateFormat
import java.util.Locale
import java.util.TimeZone

/** The small pure pieces the account and library screens lean on. */
class ClientHelpersTest {

    private fun refusal(code: Int, body: String) = retrofit2.Response.error<Unit>(
        code,
        body.toResponseBody("application/json".toMediaType()),
    )

    @Test
    fun `a server address is canonical before it is compared or stored`() {
        assertEquals("http://host:38080", normalizeServerUrl("http://host:38080"))
        assertEquals("http://host:38080", normalizeServerUrl("  http://host:38080  "))
        // A trailing slash alone is not a different server; treating it as one
        // would throw the cached notes away for nothing.
        assertEquals("http://host:38080", normalizeServerUrl("http://host:38080/"))
        assertEquals("http://host:38080", normalizeServerUrl("http://host:38080///"))
        assertEquals("", normalizeServerUrl(null))
        assertEquals("", normalizeServerUrl("   "))
    }

    @Test
    fun `refusing a server change says how much would be lost and how to proceed`() {
        assertTrue(unsyncedServerChangeMessage(1).startsWith("1 change has"))
        assertTrue(unsyncedServerChangeMessage(4).startsWith("4 changes have"))
        assertTrue(unsyncedServerChangeMessage(2).contains("sign out"))
    }

    /**
     * The device round found this one: with no connectivity, a signed-in user
     * was shown the sign-in screen — unable to reach notes already sitting on
     * the device, and unable to sign in to get at them.
     */
    @Test
    fun `an unreachable server with a stored session keeps the user signed in`() {
        val probe = sessionProbe(
            status = null, email = null, isAdmin = false,
            hasStoredSession = true, rememberedEmail = "me@example.com",
        )
        assertEquals(SessionProbe.Unreachable("me@example.com"), probe)
    }

    @Test
    fun `an unreachable server with no stored session is a sign-out`() {
        val probe = sessionProbe(
            status = null, email = null, isAdmin = false,
            hasStoredSession = false, rememberedEmail = "",
        )
        assertEquals(SessionProbe.SignedOut, probe)
    }

    @Test
    fun `a server that refuses the session signs the user out, stored cookie or not`() {
        for (status in listOf(401, 403, 404, 500)) {
            val probe = sessionProbe(
                status = status, email = null, isAdmin = false,
                hasStoredSession = true, rememberedEmail = "me@example.com",
            )
            assertEquals("status $status", SessionProbe.SignedOut, probe)
        }
    }

    @Test
    fun `a server that names the account signs the user in`() {
        val probe = sessionProbe(
            status = 200, email = "me@example.com", isAdmin = true,
            hasStoredSession = true, rememberedEmail = "stale@example.com",
        )
        assertEquals(SessionProbe.SignedIn("me@example.com", true), probe)
    }

    @Test
    fun `a success with no account in the body is not a sign-in`() {
        val probe = sessionProbe(
            status = 200, email = "", isAdmin = false,
            hasStoredSession = true, rememberedEmail = "me@example.com",
        )
        assertEquals(SessionProbe.SignedOut, probe)
    }

    /**
     * OkHttp's own wording names the machinery, and its leading slash reads
     * like a typo in the address the user just typed.
     */
    @Test
    fun `transport failures are explained in words, not exception text`() {
        assertEquals(
            "That server address could not be found",
            friendlyNetworkError("Unable to resolve host \"nope.invalid\": No address associated with hostname"),
        )
        assertTrue(
            friendlyNetworkError("Failed to connect to /192.168.1.5:38080")
                .startsWith("The server could not be reached"),
        )
        assertEquals("The server did not respond in time", friendlyNetworkError("timeout"))
        assertEquals("This needs a connection", friendlyNetworkError(null))
        assertEquals("This needs a connection", friendlyNetworkError(""))
        // Anything already readable is left as it is.
        assertEquals("Download failed (503)", friendlyNetworkError("Download failed (503)"))
    }

    @Test
    fun `a throttled sign-in is not reported as a wrong password`() {
        val res = refusal(429, """{"error":"too many failed attempts — try again later","retryAfter":60}""")
        assertEquals("too many failed attempts — try again later", signInError(res))
    }

    @Test
    fun `a throttled sign-in still says something when the body is unreadable`() {
        assertEquals(
            "Too many failed attempts — wait a few minutes and try again",
            signInError(refusal(429, "")),
        )
    }

    @Test
    fun `an ordinary refusal still reads as bad credentials`() {
        assertEquals("Invalid credentials", signInError(refusal(401, """{"error":"invalid credentials"}""")))
    }

    @Test
    fun `a share token is taken out of whatever was pasted`() {
        assertEquals("abc123", shareToken("http://notes.example.com/share/abc123"))
        assertEquals("abc123", shareToken("http://notes.example.com/share/abc123?x=1#top"))
        assertEquals("abc123", shareToken("http://notes.example.com/api/share/abc123"))
        assertEquals("abc123", shareToken("  abc123  "))
        assertEquals("", shareToken(null))
    }

    @Test
    fun `only the file types the server imports are accepted`() {
        assertEquals("notes.zip", importableName("notes.zip"))
        assertEquals("Note.MD", importableName("Note.MD"))
        assertEquals("plan.markdown", importableName("plan.markdown"))
        assertEquals("scratch.txt", importableName("scratch.txt"))
        assertEquals("notes.zip", importableName("/storage/emulated/0/Download/notes.zip"))

        assertNull(importableName("photo.png"))
        assertNull(importableName("archive.tar.gz"))
        assertNull(importableName(""))
        assertNull(importableName(null))
    }

    @Test
    fun `a share expiry is a UTC RFC3339 stamp the server can parse`() {
        val format = SimpleDateFormat("yyyy-MM-dd'T'HH:mm:ss'Z'", Locale.US)
        format.timeZone = TimeZone.getTimeZone("UTC")
        val start = format.parse("2026-03-01T12:00:00Z")!!

        assertEquals("2026-03-08T12:00:00Z", shareExpiryStamp(7, start))
        assertEquals("2026-03-31T12:00:00Z", shareExpiryStamp(30, start))
    }

    @Test
    fun `a journal date shifts a day at a time, across a month`() {
        assertEquals("2026-03-02", shiftDay("2026-03-01", 1))
        assertEquals("2026-02-28", shiftDay("2026-03-01", -1))
        assertEquals("2026-01-01", shiftDay("2025-12-31", 1))
        // An unparseable date is handed back rather than turning into 1970.
        assertEquals("not a date", shiftDay("not a date", 1))
    }

    @Test
    fun `a search snippet splits into plain and matched runs`() {
        val snippet = "the " + HIGHLIGHT_START + "quick" + HIGHLIGHT_END + " fox"

        assertEquals(
            listOf("the " to false, "quick" to true, " fox" to false),
            snippetParts(snippet),
        )
        assertEquals(listOf("no markers here" to false), snippetParts("no markers here"))
        assertTrue(snippetParts("").isEmpty())
    }

    @Test
    fun `an unterminated marker still yields the match`() {
        assertEquals(
            listOf("tail" to true),
            snippetParts(HIGHLIGHT_START + "tail"),
        )
    }
}
