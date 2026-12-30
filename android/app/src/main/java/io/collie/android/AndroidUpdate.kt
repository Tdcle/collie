package io.collie.android

import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest

internal data class AndroidUpdate(
    val code: Int,
    val name: String,
    val notes: String,
    val size: Long,
    val sha256: String,
) {
    fun shouldOffer(installed: Int, ignored: Int, manual: Boolean) =
        code > installed && (manual || code != ignored)

    fun saveVerified(input: InputStream, directory: File, progress: (Int) -> Unit): File {
        directory.mkdirs()
        val target = File(directory, "collie-android-v$code.apk")
        val temp = File.createTempFile("download-", ".part", directory)
        try {
            val digest = MessageDigest.getInstance("SHA-256")
            var total = 0L
            var last = -1
            temp.outputStream().use { output ->
                val buffer = ByteArray(32 * 1024)
                while (true) {
                    val n = input.read(buffer)
                    if (n == -1) break
                    total += n
                    if (total > size) throw InvalidApk()
                    digest.update(buffer, 0, n)
                    output.write(buffer, 0, n)
                    val percent = (total * 100 / size).toInt()
                    if (percent != last) progress(percent)
                    last = percent
                }
            }
            val actual = digest.digest().joinToString("") { "%02x".format(it) }
            if (total != size || actual != sha256) throw InvalidApk()
            if (!temp.renameTo(target)) throw IOException("Cannot save APK")
            return target
        } finally {
            temp.delete()
        }
    }

    class InvalidApk : IOException()
    class LoginRequired : IOException()

    companion object {
        const val LATEST = "/api/client/android/latest"
        const val APK = "/api/client/android/apk"
        private const val MAX_APK = 64L * 1024 * 1024
        private const val MAX_METADATA = 64 * 1024

        fun parse(json: String): AndroidUpdate? {
            val obj = JSONObject(json)
            if (!obj.getBoolean("available")) return null
            require(obj.getString("download_url") == APK)
            val code = obj.get("version_code").toString().toInt()
            val size = obj.get("size").toString().toLong()
            val name = obj.getString("version_name").trim()
            val sha = obj.getString("sha256").lowercase()
            require(code > 0 && size in 1..MAX_APK && name.isNotEmpty() && name.length <= 128)
            require(sha.matches(Regex("[0-9a-f]{64}")))
            return AndroidUpdate(code, name, obj.optString("notes").trim(), size, sha)
        }

        fun endpoint(hub: String, path: String): String {
            require(path == LATEST || path == APK)
            return HubPolicy.normalizeHubUrl(hub).getOrThrow() + path
        }

        fun latest(input: InputStream): AndroidUpdate? {
            val bytes = ByteArrayOutputStream()
            val buffer = ByteArray(4096)
            while (true) {
                val n = input.read(buffer)
                if (n == -1) break
                require(bytes.size() + n <= MAX_METADATA)
                bytes.write(buffer, 0, n)
            }
            return parse(bytes.toString("UTF-8"))
        }

        fun <T> request(url: String, cookie: String?, read: (InputStream) -> T): T {
            val connection = URL(url).openConnection() as HttpURLConnection
            try {
                connection.instanceFollowRedirects = false
                connection.connectTimeout = 10_000
                connection.readTimeout = 20_000
                connection.useCaches = false
                connection.setRequestProperty("Accept-Encoding", "identity")
                if (!cookie.isNullOrBlank()) connection.setRequestProperty("Cookie", cookie)
                when (val status = connection.responseCode) {
                    200 -> return connection.inputStream.use(read)
                    401, 403 -> throw LoginRequired()
                    else -> throw IOException("HTTP $status")
                }
            } finally {
                connection.disconnect()
            }
        }
    }
}
