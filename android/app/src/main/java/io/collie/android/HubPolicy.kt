package io.collie.android

import java.net.URI
import java.util.Locale
import kotlin.math.abs

enum class UrlAction {
    STAY_IN_WEBVIEW,
    OPEN_EXTERNAL,
    IGNORE,
}

object HubPolicy {
    const val DEFAULT_HASH = "#/collie"
    private const val MAX_URL_LENGTH = 1024
    private const val MAX_HASH_LENGTH = 240
    private val HASH_PATTERN = Regex("""^#/[A-Za-z0-9._~/%:?=&+\-]{0,$MAX_HASH_LENGTH}$""")
    private val EXTERNAL_SCHEMES = setOf("mailto", "tel")

    class HubAddress(val base: String, val initialRequest: String)

    fun normalizeHubUrl(raw: String?): Result<String> = parseHubAddress(raw).map { it.base }

    fun parseHubAddress(raw: String?): Result<HubAddress> {
        val trimmed = raw?.trim().orEmpty()
        if (trimmed.isEmpty()) {
            return Result.failure(IllegalArgumentException("empty"))
        }
        if (trimmed.length > MAX_URL_LENGTH || trimmed.any { it.isWhitespace() || it.code < 0x20 || it.code == 0x7F }) {
            return Result.failure(IllegalArgumentException("invalid"))
        }
        val uri = try {
            URI(trimmed)
        } catch (_: Exception) {
            return Result.failure(IllegalArgumentException("invalid"))
        }
        val scheme = uri.scheme?.lowercase(Locale.ROOT)
        if (scheme != "http" && scheme != "https") {
            return Result.failure(IllegalArgumentException("scheme"))
        }
        val host = uri.host?.lowercase(Locale.ROOT)
        if (host.isNullOrEmpty() || uri.rawUserInfo != null) {
            return Result.failure(IllegalArgumentException("invalid"))
        }
        val port = uri.port
        if (port != -1 && port !in 1..65535) {
            return Result.failure(IllegalArgumentException("invalid"))
        }
        val formattedHost = if (':' in host && !host.startsWith('[')) "[$host]" else host
        val includePort = port != -1 && !((scheme == "http" && port == 80) || (scheme == "https" && port == 443))
        val authority = if (includePort) "$formattedHost:$port" else formattedHost
        val rawPath = uri.rawPath.orEmpty()
        val path = when {
            rawPath.isEmpty() || rawPath == "/" -> ""
            else -> rawPath.trimEnd('/')
        }
        // Only the first WebView request may carry the login parameters.
        val base = "$scheme://$authority$path"
        val query = uri.rawQuery.orEmpty().split('&')
            .filter { it.startsWith("pair=") || it.startsWith("t=") }
            .joinToString("&")
        return Result.success(HubAddress(base, if (query.isEmpty()) base else "$base?$query"))
    }

    fun normalizedOrigin(raw: String?): String? {
        val trimmed = raw?.trim().orEmpty()
        if (trimmed.isEmpty()) return null
        val uri = try {
            URI(trimmed)
        } catch (_: Exception) {
            return null
        }
        val scheme = uri.scheme?.lowercase(Locale.ROOT) ?: return null
        if (scheme != "http" && scheme != "https") return null
        val host = uri.host?.lowercase(Locale.ROOT)?.takeIf { it.isNotEmpty() } ?: return null
        val formattedHost = if (':' in host && !host.startsWith('[')) "[$host]" else host
        val port = when {
            uri.port in 1..65535 -> uri.port
            uri.port != -1 -> return null
            scheme == "https" -> 443
            else -> 80
        }
        return "$scheme://$formattedHost:$port"
    }

    fun isSameOrigin(hubUrl: String?, candidateUrl: String?): Boolean {
        val hubOrigin = normalizedOrigin(hubUrl) ?: return false
        val candidateOrigin = normalizedOrigin(candidateUrl) ?: return false
        return hubOrigin == candidateOrigin
    }

    fun decideNavigation(hubUrl: String?, targetUrl: String?): UrlAction {
        val candidate = targetUrl?.trim().orEmpty()
        if (candidate.isEmpty()) return UrlAction.IGNORE
        if (candidate.equals("about:blank", ignoreCase = true)) return UrlAction.STAY_IN_WEBVIEW
        val uri = try {
            URI(candidate)
        } catch (_: Exception) {
            return UrlAction.IGNORE
        }
        val scheme = uri.scheme?.lowercase(Locale.ROOT) ?: return UrlAction.IGNORE
        return when (scheme) {
            "http", "https" -> {
                if (uri.host.isNullOrEmpty()) {
                    UrlAction.IGNORE
                } else if (isSameOrigin(hubUrl, candidate)) {
                    UrlAction.STAY_IN_WEBVIEW
                } else {
                    UrlAction.OPEN_EXTERNAL
                }
            }
            in EXTERNAL_SCHEMES -> UrlAction.OPEN_EXTERNAL
            else -> UrlAction.IGNORE
        }
    }

    fun sanitizeHash(raw: String?): String {
        val trimmed = raw?.trim().orEmpty()
        if (trimmed.isEmpty() || !HASH_PATTERN.matches(trimmed) || ".." in trimmed) {
            return DEFAULT_HASH
        }
        return trimmed
    }

    fun buildHashUrl(hubUrl: String, hash: String?): String {
        val base = hubUrl.substringBefore('?').substringBefore('#').trimEnd('/')
        return "$base/${sanitizeHash(hash)}"
    }

    fun buildHashJumpScript(hash: String?): String {
        val safeHash = sanitizeHash(hash).replace("\\", "\\\\").replace("'", "\\'")
        return "(function(){var h='$safeHash';if(location.hash!==h){location.hash=h;}})();"
    }

    fun sanitizeNotificationText(raw: String?, maxLen: Int): String {
        val collapsed = raw.orEmpty()
            .replace(Regex("[\\u0000-\\u001F\\u007F]+"), " ")
            .replace(Regex("\\s+"), " ")
            .trim()
        if (collapsed.isEmpty() || maxLen <= 0) return ""
        val codePointCount = collapsed.codePointCount(0, collapsed.length)
        if (codePointCount <= maxLen) return collapsed
        val endIndex = collapsed.offsetByCodePoints(0, maxLen)
        return collapsed.substring(0, endIndex)
    }

    fun notificationIdForTag(tag: String?): Int {
        val key = tag?.trim().orEmpty().ifEmpty { "collie-default" }
        val h = key.hashCode()
        return if (h == Int.MIN_VALUE) 1 else (abs(h) % 900_000) + 1000
    }
}
