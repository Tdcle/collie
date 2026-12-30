package io.collie.android

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.rules.TemporaryFolder
import java.io.IOException
import java.io.InputStream
import java.net.InetAddress
import java.net.ServerSocket
import java.security.MessageDigest
import kotlin.concurrent.thread

class AndroidUpdateTest {
    @get:Rule val cache = TemporaryFolder()

    private val apk = ByteArray(70_000) { it.toByte() }
    private val sha = MessageDigest.getInstance("SHA-256").digest(apk).joinToString("") { "%02x".format(it) }
    private val metadata = """
        {"available":true,"version_code":3,"version_name":"0.3.0","size":70000,
         "sha256":"$sha","notes":"体验改进","download_url":"/api/client/android/apk"}
    """.trimIndent()
    private val release = AndroidUpdate.parse(metadata)!!

    @Test
    fun parsesPublishedAndEmptyResponses() {
        assertNull(AndroidUpdate.parse("""{"available":false}"""))
        assertEquals(AndroidUpdate(3, "0.3.0", "体验改进", 70000, sha), release)
        assertEquals(release, AndroidUpdate.latest(metadata.byteInputStream()))
        for (bad in listOf(
            metadata.replace(sha, "broken"),
            metadata.replace("70000", "67108865"),
            metadata.replace(":3,", ":0,"),
            metadata.replace(":3,", ":3.1,"),
            metadata.replace(AndroidUpdate.APK, "https://other.example/app.apk"),
        )) {
            assertThrows(IllegalArgumentException::class.java) { AndroidUpdate.parse(bad) }
        }
        assertThrows(IllegalArgumentException::class.java) {
            AndroidUpdate.latest((metadata + " ".repeat(65536)).byteInputStream())
        }
    }

    @Test
    fun offersOnlyNewVersionsAndManualCheckOverridesIgnore() {
        assertFalse(release.shouldOffer(3, 0, true))
        assertFalse(release.shouldOffer(4, 0, false))
        assertFalse(release.shouldOffer(2, 3, false))
        assertTrue(release.shouldOffer(2, 3, true))
        assertTrue(release.shouldOffer(2, 2, false))
    }

    @Test
    fun preservesHubPrefixAndRemovesLoginParameters() {
        val base = "https://EXAMPLE.com:443/collie///?t=secret#/collie"
        assertEquals("https://example.com/collie/api/client/android/latest", AndroidUpdate.endpoint(base, AndroidUpdate.LATEST))
        assertEquals("http://[::1]:8080/api/client/android/apk", AndroidUpdate.endpoint("http://[::1]:8080/", AndroidUpdate.APK))
        assertThrows(IllegalArgumentException::class.java) { AndroidUpdate.endpoint(base, "//evil.example") }
    }

    @Test
    fun savesOnlyCompleteVerifiedFiles() {
        val progress = mutableListOf<Int>()
        val result = release.saveVerified(apk.inputStream(), cache.root) { progress.add(it) }
        assertEquals("collie-android-v3.apk", result.name)
        assertArrayEquals(apk, result.readBytes())
        assertEquals(100, progress.last())
        assertTrue(progress.zipWithNext().all { it.first < it.second })
        assertEquals(listOf(result), cache.root.listFiles()!!.toList())
    }

    @Test
    fun cleansPartialFilesOnWrongHashLengthOrNetworkFailure() {
        for (bad in listOf(apk.reversedArray(), apk.copyOf(apk.size - 1), apk.copyOf(apk.size + 1))) {
            assertThrows(AndroidUpdate.InvalidApk::class.java) {
                release.saveVerified(bad.inputStream(), cache.root) {}
            }
        }
        val broken = object : InputStream() {
            var count = 0
            override fun read(): Int = if (++count < 40000) 42 else throw IOException("connection lost")
        }
        assertThrows(IOException::class.java) { release.saveVerified(broken, cache.root) {} }
        assertTrue(cache.root.listFiles()!!.isEmpty())
    }

    @Test
    fun sendsCookieForBothRequestsAndRefusesRedirects() {
        val server = ServerSocket(0, 5, InetAddress.getByName("127.0.0.1"))
        val hub = "http://127.0.0.1:${server.localPort}"
        val cookie = "collie_token=phone"
        val worker = thread(isDaemon = true) {
            repeat(4) {
                server.accept().use { socket ->
                    socket.soTimeout = 5000
                    val input = socket.getInputStream().bufferedReader()
                    val path = input.readLine().split(' ')[1]
                    val headers = generateSequence { input.readLine() }.takeWhile { it.isNotEmpty() }.toList()
                    val status = when {
                        "Cookie: $cookie" !in headers -> "401 Unauthorized"
                        path == "/redirect" -> "302 Found\r\nLocation: $hub${AndroidUpdate.APK}"
                        else -> "200 OK"
                    }
                    val body = if (path == AndroidUpdate.LATEST) metadata.toByteArray() else apk
                    val head = "HTTP/1.1 $status\r\nConnection: close\r\nContent-Length: ${body.size}\r\n\r\n"
                    socket.getOutputStream().write(head.toByteArray())
                    if (status == "200 OK") socket.getOutputStream().write(body)
                }
            }
        }
        try {
            val remote = AndroidUpdate.request(hub + AndroidUpdate.LATEST, cookie, AndroidUpdate::latest)!!
            val file = AndroidUpdate.request(hub + AndroidUpdate.APK, cookie) {
                remote.saveVerified(it, cache.root) {}
            }
            assertArrayEquals(apk, file.readBytes())
            assertThrows(AndroidUpdate.LoginRequired::class.java) {
                AndroidUpdate.request(hub + AndroidUpdate.LATEST, null, AndroidUpdate::latest)
            }
            val error = assertThrows(IOException::class.java) { AndroidUpdate.request("$hub/redirect", cookie) { it.read() } }
            assertEquals("HTTP 302", error.message)
        } finally {
            server.close()
            worker.join(5000)
        }
    }
}
