package io.collie.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class HubPolicyTest {
    @Test
    fun normalizeHubUrlValidatesAndCanonicalizes() {
        assertEquals("https://hub.example.com", HubPolicy.normalizeHubUrl("  HTTPS://Hub.Example.COM/  ").getOrNull())
        assertEquals("https://hub.example.com", HubPolicy.normalizeHubUrl("https://hub.example.com:443/").getOrNull())
        assertEquals("http://192.0.2.10:17788", HubPolicy.normalizeHubUrl("http://192.0.2.10:17788/").getOrNull())
        assertEquals("http://hub.example.com/collie", HubPolicy.normalizeHubUrl("http://hub.example.com:80/collie/#top").getOrNull())
        assertEquals("http://[::1]:8080", HubPolicy.normalizeHubUrl("http://[::1]:8080/").getOrNull())
    }

    @Test
    fun pairingParametersAreOnlySentOnTheInitialRequest() {
        val raw = " HTTPS://Hub.Example.COM:443/?pair=abc%2B123&debug=1#/private?token=abc "
        val address = HubPolicy.parseHubAddress(raw).getOrThrow()
        assertEquals("https://hub.example.com", address.base)
        val initial = address.initialRequest
        assertEquals("https://hub.example.com?pair=abc%2B123", initial)
        assertEquals("https://hub.example.com", HubPolicy.normalizeHubUrl(initial).getOrThrow())
        assertEquals("https://hub.example.com", HubPolicy.normalizeHubUrl(raw).getOrThrow())
        assertEquals("https://hub.example.com/#/collie", HubPolicy.buildHashUrl(initial, null))
        assertTrue(HubPolicy.parseHubAddress("https://user:pass@hub.example.com/?pair=x").isFailure)
    }

    @Test
    fun subpathsAndPortsSurviveScrubbingWithoutReplayingCredentials() {
        val base = "http://[::1]:8080/collie%20hub"
        val old = "$base/?extra=x&t=abc%26d#frag"
        assertEquals("$base?t=abc%26d", HubPolicy.parseHubAddress(old).getOrThrow().initialRequest)
        assertEquals(base, HubPolicy.normalizeHubUrl(old).getOrThrow())
        assertEquals(base, HubPolicy.parseHubAddress("$base/?other=1#?pair=secret").getOrThrow().initialRequest)
        assertEquals(base, HubPolicy.parseHubAddress(base).getOrThrow().initialRequest)
    }

    @Test
    fun normalizeHubUrlRejectsInvalidInputs() {
        assertEquals("empty", HubPolicy.normalizeHubUrl("   ").exceptionOrNull()?.message)
        assertEquals("scheme", HubPolicy.normalizeHubUrl("javascript:alert(1)").exceptionOrNull()?.message)
        assertEquals("scheme", HubPolicy.normalizeHubUrl("ftp://hub.example.com").exceptionOrNull()?.message)
        assertTrue(HubPolicy.normalizeHubUrl("https://").isFailure)
        assertTrue(HubPolicy.normalizeHubUrl("https://user:pass@hub.example.com").isFailure)
        assertTrue(HubPolicy.normalizeHubUrl("https://hub.example.com:99999").isFailure)
        assertTrue(HubPolicy.normalizeHubUrl("https://hub.example.com/a b").isFailure)
    }

    @Test
    fun sameOriginAndNavigationRouting() {
        assertEquals("https://hub.example.com:443", HubPolicy.normalizedOrigin("https://HUB.EXAMPLE.COM/app"))
        assertEquals("http://192.0.2.10:80", HubPolicy.normalizedOrigin("http://192.0.2.10"))
        assertNull(HubPolicy.normalizedOrigin("mailto:user@example.com"))

        assertTrue(HubPolicy.isSameOrigin("https://hub.example.com", "https://hub.example.com:443/#/collie"))
        assertFalse(HubPolicy.isSameOrigin("https://hub.example.com", "http://hub.example.com/#/collie"))
        assertFalse(HubPolicy.isSameOrigin("https://hub.example.com:8443", "https://hub.example.com:443/"))

        assertEquals(UrlAction.STAY_IN_WEBVIEW, HubPolicy.decideNavigation("https://hub.example.com", "https://hub.example.com/#/p/123"))
        assertEquals(UrlAction.STAY_IN_WEBVIEW, HubPolicy.decideNavigation("https://hub.example.com", "about:blank"))
        assertEquals(UrlAction.OPEN_EXTERNAL, HubPolicy.decideNavigation("https://hub.example.com", "https://docs.example.org/guide"))
        assertEquals(UrlAction.OPEN_EXTERNAL, HubPolicy.decideNavigation("https://hub.example.com", "mailto:support@example.org"))
        assertEquals(UrlAction.IGNORE, HubPolicy.decideNavigation("https://hub.example.com", "javascript:void(0)"))
        assertEquals(UrlAction.IGNORE, HubPolicy.decideNavigation("https://hub.example.com", "file:///etc/passwd"))
        assertEquals(UrlAction.IGNORE, HubPolicy.decideNavigation("https://hub.example.com", "intent://scan/#Intent;end"))
    }

    @Test
    fun hashSanitizationAndJumpHelpers() {
        assertEquals("#/collie", HubPolicy.sanitizeHash(null))
        assertEquals("#/collie", HubPolicy.sanitizeHash(""))
        assertEquals("#/p/%251", HubPolicy.sanitizeHash("#/p/%251"))
        assertEquals("#/collie?entry=e42", HubPolicy.sanitizeHash("#/collie?entry=e42"))
        assertEquals("#/collie", HubPolicy.sanitizeHash("#/../../etc/passwd"))
        assertEquals("#/collie", HubPolicy.sanitizeHash("#/collie';alert(1);//"))

        assertEquals("https://hub.example.com/#/p/%251", HubPolicy.buildHashUrl("https://hub.example.com/", "#/p/%251"))
        assertTrue(HubPolicy.buildHashJumpScript("#/p/%251").contains("location.hash=h"))
        assertTrue(HubPolicy.buildHashJumpScript("invalid'quote").contains("#/collie"))
    }

    @Test
    fun notificationSanitizationAndTagId() {
        assertEquals("Collie 新回复", HubPolicy.sanitizeNotificationText("  Collie\n\t新回复\u0000 ", 40))
        val emoji = "\uD83D\uDC15".repeat(10)
        assertEquals("\uD83D\uDC15".repeat(5), HubPolicy.sanitizeNotificationText(emoji, 5))
        assertEquals("", HubPolicy.sanitizeNotificationText(" \n\t ", 20))

        val id1 = HubPolicy.notificationIdForTag("collie-reply")
        val id2 = HubPolicy.notificationIdForTag("collie-reply")
        val id3 = HubPolicy.notificationIdForTag("other-tag")
        assertEquals(id1, id2)
        assertTrue(id1 >= 1000)
        assertTrue(id3 >= 1000)
    }
}
