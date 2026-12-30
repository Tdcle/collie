package io.collie.android

import android.app.Dialog
import android.content.Context
import android.content.res.Configuration
import android.os.Build
import android.view.View
import android.view.WindowManager
import android.view.inputmethod.EditorInfo
import android.widget.EditText
import android.widget.TextView
import androidx.core.view.ViewCompat
import androidx.core.view.WindowCompat
import androidx.core.view.WindowInsetsCompat

internal class ShellSheet(context: Context) : Dialog(context, R.style.Theme_Collie_Sheet) {
    private val root = layoutInflater.inflate(R.layout.shell_sheet, null)
    private val title = root.findViewById<TextView>(R.id.sheet_title)
    var onClose: (() -> Unit)? = null

    override fun onDetachedFromWindow() {
        onClose?.invoke()
        super.onDetachedFromWindow()
    }

    init {
        setContentView(root)
        val win = requireNotNull(window)
        WindowCompat.setDecorFitsSystemWindows(win, false)
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) {
            @Suppress("DEPRECATION")
            win.setSoftInputMode(WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE)
        }
        val night = context.resources.configuration.uiMode and Configuration.UI_MODE_NIGHT_MASK
        WindowCompat.getInsetsController(win, root).isAppearanceLightNavigationBars =
            night != Configuration.UI_MODE_NIGHT_YES
        val panel = root.findViewById<View>(R.id.sheet_panel)
        ViewCompat.setOnApplyWindowInsetsListener(root) { view, insets ->
            val safe = insets.getInsets(
                WindowInsetsCompat.Type.systemBars() or WindowInsetsCompat.Type.displayCutout() or
                    WindowInsetsCompat.Type.ime(),
            )
            view.setPadding(0, safe.top, 0, 0)
            panel.setPadding(safe.left, 0, safe.right, safe.bottom)
            WindowInsetsCompat.CONSUMED
        }
        root.setOnClickListener { cancel() }
    }

    fun menu(hub: String?, onAction: (Int) -> Unit) {
        title.setText(R.string.shortcut_menu)
        root.findViewById<View>(R.id.menu_actions).visibility = View.VISIBLE
        root.findViewById<TextView>(R.id.menu_hub).text = hub ?: context.getString(R.string.no_hub)
        root.findViewById<TextView>(R.id.current_version).text =
            context.getString(R.string.current_version, BuildConfig.VERSION_NAME)
        val actions = listOf(
            R.id.menu_reload, R.id.menu_change_hub, R.id.menu_open_browser, R.id.menu_notifications, R.id.menu_update,
        )
        for (id in actions) {
            val button = root.findViewById<View>(id)
            if (hub == null && id != R.id.menu_change_hub && id != R.id.menu_notifications) {
                button.isEnabled = false
                button.alpha = 0.4f
            }
            button.setOnClickListener {
                dismiss()
                onAction(id)
            }
        }
    }

    fun setup(hub: String?, onConnect: (HubPolicy.HubAddress) -> Unit) {
        title.setText(if (hub == null) R.string.setup_title else R.string.menu_change_hub)
        root.findViewById<View>(R.id.hub_form).visibility = View.VISIBLE
        val cancelButton = root.findViewById<View>(R.id.btn_cancel_setup)
        if (hub == null) {
            cancelButton.visibility = View.GONE
            root.setOnClickListener(null)
        } else {
            cancelButton.setOnClickListener { cancel() }
        }
        val input = root.findViewById<EditText>(R.id.hub_url_input)
        val error = root.findViewById<TextView>(R.id.hub_url_error)
        input.setText(hub)
        input.setSelection(input.length())

        fun submit() {
            HubPolicy.parseHubAddress(input.text.toString()).fold(
                onSuccess = { address ->
                    input.text.clear()
                    dismiss()
                    onConnect(address)
                },
                onFailure = { err ->
                    val message = when (err.message) {
                        "empty" -> R.string.err_hub_empty
                        "scheme" -> R.string.err_hub_scheme
                        else -> R.string.err_hub_invalid
                    }
                    error.setText(message)
                    error.visibility = View.VISIBLE
                },
            )
        }
        root.findViewById<View>(R.id.btn_connect).setOnClickListener { submit() }
        input.setOnEditorActionListener { _, action, _ ->
            if (action != EditorInfo.IME_ACTION_GO && action != EditorInfo.IME_ACTION_DONE) {
                return@setOnEditorActionListener false
            }
            submit()
            true
        }
    }
}
