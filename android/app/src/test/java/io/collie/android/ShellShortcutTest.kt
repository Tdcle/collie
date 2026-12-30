package io.collie.android

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class ShellShortcutTest {
    @Test
    fun freshLaunchesResolveOnlyTheTwoLauncherActions() {
        assertEquals(ShellShortcut.MENU, ShellShortcut.resolve("io.collie.android.action.SHOW_MENU", false))
        assertEquals(ShellShortcut.CHANGE_HUB, ShellShortcut.resolve("io.collie.android.action.CHANGE_HUB", false))
        assertNull(ShellShortcut.resolve("android.intent.action.MAIN", false))
        assertNull(ShellShortcut.resolve(CollieNotifier.ACTION_OPEN_HASH, false))
    }

    @Test
    fun restoredOrConsumedActionsCannotReopenSheets() {
        for (shortcut in ShellShortcut.entries) {
            assertNull(ShellShortcut.resolve(shortcut.action, restored = true))
        }
        assertNull(ShellShortcut.resolve(null, restored = false))
    }
}
