package org.hamisystems.hamilive;

import android.Manifest;
import android.app.Activity;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.graphics.Color;
import android.graphics.Insets;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.provider.Settings;
import android.view.Gravity;
import android.view.View;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.view.WindowManager;
import android.webkit.CookieManager;
import android.webkit.JavascriptInterface;
import android.webkit.PermissionRequest;
import android.webkit.RenderProcessGoneDetail;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebResourceResponse;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.TextView;

import java.io.IOException;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Pattern;

/**
 * Shows Hami Live's page. The page is part of the app; only its requests to the
 * server and the video use the network. The page runs under the server's own
 * address, so that sign-in and camera work as in a browser.
 */
public final class MainActivity extends Activity {
    private static final int BACKGROUND = Color.rgb(7, 11, 20);
    private static final int DEVICES = 1;
    private static final int OLDEST_WEBVIEW = 92;
    private static final Pattern SCREEN = Pattern.compile("/(?:(?:r|studio)/[A-Za-z0-9_-]{1,64}/?|(?:studio|you|admin)/?)?");
    private static final Map<String, String> FILES = Map.of(
        "/app.js", "text/javascript", "/app.css", "text/css", "/icon.svg", "image/svg+xml", "/app.webmanifest", "application/manifest+json");
    // The same rules as the server gives to browsers.
    private static final String CONTENT_POLICY = "default-src 'none'; script-src 'self' 'wasm-unsafe-eval' https://cdn.jsdelivr.net/npm/deepar@5.6.22/js/deepar.js; style-src 'self'; img-src 'self' data: blob:; "
        + "media-src 'self' blob:; connect-src 'self' https://cdn.jsdelivr.net/npm/deepar@5.6.22/; worker-src 'self' blob:; manifest-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'";

    private FrameLayout root;
    private WebView web;
    private Uri origin;
    private PermissionRequest waitingForPermission;
    private String address = "/";

    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        root = new FrameLayout(this);
        root.setBackgroundColor(BACKGROUND);
        setContentView(root);
        avoidSystemBars();
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            getOnBackInvokedDispatcher().registerOnBackInvokedCallback(0, this::goBack);
        }

        origin = Uri.parse(BuildConfig.HAMI_LIVE_API_ORIGIN);
        if (origin.getHost() == null) {
            showNotice("This build of Hami Live has no server",
                "Developers set it when they build the app: -PhamiLiveApiOrigin=https://live.example.com", null, null);
            return;
        }
        String link = roomLink(getIntent());
        if (link != null) address = link;
        showPage();
    }

    // Links to rooms open the running app instead of a second one.
    @Override
    protected void onNewIntent(Intent intent) {
        super.onNewIntent(intent);
        String link = roomLink(intent);
        if (link == null || web == null) return;
        address = link;
        web.evaluateJavascript("window.HamiLiveOpen && HamiLiveOpen(" + quote(link) + ")", null);
    }

    private String roomLink(Intent intent) {
        Uri link = intent == null ? null : intent.getData();
        if (link == null || !isOwn(link) || link.getPath() == null || !link.getPath().startsWith("/r/") || !SCREEN.matcher(link.getPath()).matches()) return null;
        return link.getPath() + (link.getEncodedFragment() == null ? "" : "#" + link.getEncodedFragment());
    }

    private static String quote(String text) {
        return org.json.JSONObject.quote(text);
    }

    // --- the page ---------------------------------------------------------------

    private void showPage() {
        PackageInfo engine = WebView.getCurrentWebViewPackage();
        if (engine == null || major(engine.versionName) < OLDEST_WEBVIEW) {
            String name = engine == null ? "com.google.android.webview" : engine.packageName;
            showNotice("Please update “Android System WebView”", "Hami Live needs a newer version to show live video.", "Update", view -> openStore(name));
            return;
        }
        WebView.setWebContentsDebuggingEnabled(BuildConfig.DEBUG);
        web = new WebView(this);
        web.setBackgroundColor(BACKGROUND);
        web.setOverScrollMode(View.OVER_SCROLL_NEVER);
        WebSettings settings = web.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setMediaPlaybackRequiresUserGesture(false);
        settings.setAllowFileAccess(false);
        settings.setAllowContentAccess(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        settings.setGeolocationEnabled(false);
        CookieManager.getInstance().setAcceptThirdPartyCookies(web, false);
        web.addJavascriptInterface(new Bridge(), "HamiNative");
        web.setWebViewClient(new Pages());
        web.setWebChromeClient(new WebChromeClient() {
            @Override
            public void onPermissionRequest(PermissionRequest request) {
                runOnUiThread(() -> allowDevices(request));
            }

            @Override
            public void onPermissionRequestCanceled(PermissionRequest request) {
                if (waitingForPermission == request) waitingForPermission = null;
            }
        });
        root.removeAllViews();
        root.addView(web, new FrameLayout.LayoutParams(-1, -1));
        web.loadUrl(origin + address);
    }

    private static int major(String version) {
        try {
            return Integer.parseInt(version.split("\\.")[0]);
        } catch (RuntimeException error) {
            return 0;
        }
    }

    private boolean isOwn(Uri uri) {
        return origin.getScheme() != null && origin.getScheme().equalsIgnoreCase(uri.getScheme())
            && origin.getHost().equalsIgnoreCase(uri.getHost()) && origin.getPort() == uri.getPort();
    }

    private final class Pages extends WebViewClient {
        @Override
        public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
            Uri uri = request.getUrl();
            if (isOwn(uri)) return false;
            // Links of the service, for example its privacy notice, open outside.
            if (request.hasGesture() && ("https".equals(uri.getScheme()) || "mailto".equals(uri.getScheme()))) open(new Intent(Intent.ACTION_VIEW, uri));
            return true;
        }

        // The page and its files come from the app, everything else of this
        // address from the server.
        @Override
        public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest request) {
            Uri uri = request.getUrl();
            if (!isOwn(uri)) return new WebResourceResponse("text/plain", "utf-8", 403, "Forbidden", Map.of(), null);
            String path = uri.getPath() == null ? "/" : uri.getPath();
            boolean screen = SCREEN.matcher(path).matches();
            if (!"GET".equals(request.getMethod()) || !(screen || FILES.containsKey(path))) return null;
            Map<String, String> headers = new HashMap<>();
            headers.put("Cache-Control", "no-store");
            headers.put("Content-Security-Policy", CONTENT_POLICY);
            headers.put("X-Content-Type-Options", "nosniff");
            headers.put("Referrer-Policy", "no-referrer");
            try {
                return new WebResourceResponse(screen ? "text/html" : FILES.get(path), "utf-8", 200, "OK", headers,
                    getAssets().open(screen ? "index.html" : path.substring(1)));
            } catch (IOException error) {
                return new WebResourceResponse("text/plain", "utf-8", 404, "Not Found", headers, null);
            }
        }

        @Override
        public void doUpdateVisitedHistory(WebView view, String url, boolean isReload) {
            Uri uri = Uri.parse(url);
            if (isOwn(uri) && uri.getPath() != null) address = uri.getPath();
        }

        // Android ends the page's process when memory is short. Without this,
        // the whole app would end too.
        @Override
        public boolean onRenderProcessGone(WebView view, RenderProcessGoneDetail detail) {
            if (view != web) return true;
            closePage();
            showPage();
            return true;
        }
    }

    // --- camera and microphone ----------------------------------------------------

    private void allowDevices(PermissionRequest request) {
        List<String> missing = new ArrayList<>();
        if (!isOwn(request.getOrigin())) {
            request.deny();
            return;
        }
        for (String resource : request.getResources()) {
            String permission = permissionFor(resource);
            if (permission == null) {
                request.deny();
                return;
            }
            if (checkSelfPermission(permission) != PackageManager.PERMISSION_GRANTED) missing.add(permission);
        }
        if (missing.isEmpty()) {
            request.grant(request.getResources());
            return;
        }
        if (waitingForPermission != null) waitingForPermission.deny();
        waitingForPermission = request;
        requestPermissions(missing.toArray(new String[0]), DEVICES);
    }

    private static String permissionFor(String resource) {
        if (PermissionRequest.RESOURCE_VIDEO_CAPTURE.equals(resource)) return Manifest.permission.CAMERA;
        if (PermissionRequest.RESOURCE_AUDIO_CAPTURE.equals(resource)) return Manifest.permission.RECORD_AUDIO;
        return null;
    }

    @Override
    public void onRequestPermissionsResult(int code, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(code, permissions, results);
        PermissionRequest request = waitingForPermission;
        waitingForPermission = null;
        if (code != DEVICES || request == null) return;
        for (String resource : request.getResources()) {
            if (checkSelfPermission(permissionFor(resource)) != PackageManager.PERMISSION_GRANTED) {
                request.deny(); // the page then opens the device that is allowed
                return;
            }
        }
        request.grant(request.getResources());
    }

    // --- what the page can ask for ----------------------------------------------------

    private final class Bridge {
        @JavascriptInterface
        public void keepAwake(boolean on) {
            runOnUiThread(() -> {
                if (on) getWindow().addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
                else getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
            });
        }

        @JavascriptInterface
        public boolean allowed(String device) {
            String permission = "camera".equals(device) ? Manifest.permission.CAMERA : Manifest.permission.RECORD_AUDIO;
            return checkSelfPermission(permission) == PackageManager.PERMISSION_GRANTED;
        }

        @JavascriptInterface
        public void share(String title, String link) {
            Intent send = new Intent(Intent.ACTION_SEND).setType("text/plain").putExtra(Intent.EXTRA_SUBJECT, title).putExtra(Intent.EXTRA_TEXT, link);
            startActivity(Intent.createChooser(send, null));
        }

        @JavascriptInterface
        public void openSettings() {
            startActivity(new Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, Uri.fromParts("package", getPackageName(), null)));
        }
    }

    // --- window, back and the end -------------------------------------------------------

    // The page stays between the status bar and the navigation bar, and above the keyboard.
    private void avoidSystemBars() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.R) return; // the system does it by itself
        getWindow().setDecorFitsSystemWindows(false);
        root.setOnApplyWindowInsetsListener((view, insets) -> {
            Insets bars = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
            view.setPadding(bars.left, bars.top, bars.right, bars.bottom);
            return WindowInsets.CONSUMED;
        });
        WindowInsetsController controller = root.getWindowInsetsController();
        if (controller != null) {
            controller.setSystemBarsAppearance(0, WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS);
        }
    }

    @Override
    @SuppressWarnings("deprecation") // Android 12 and older
    public void onBackPressed() {
        goBack();
    }

    private void goBack() {
        if (web == null) {
            finish();
            return;
        }
        web.evaluateJavascript("Boolean(window.HamiLiveBack && HamiLiveBack())", used -> {
            if (!"true".equals(used)) moveTaskToBack(true);
        });
    }

    @Override
    protected void onStart() {
        super.onStart();
        if (web != null) web.onResume();
    }

    @Override
    protected void onStop() {
        CookieManager.getInstance().flush();
        if (web != null) web.onPause();
        super.onStop();
    }

    @Override
    protected void onDestroy() {
        closePage();
        super.onDestroy();
    }

    private void closePage() {
        if (web == null) return;
        root.removeView(web);
        web.destroy();
        web = null;
        waitingForPermission = null;
        getWindow().clearFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON);
    }

    // --- without a page ---------------------------------------------------------------------

    private void showNotice(String title, String text, String action, View.OnClickListener onAction) {
        LinearLayout page = new LinearLayout(this);
        page.setOrientation(LinearLayout.VERTICAL);
        page.setGravity(Gravity.CENTER);
        int space = Math.round(28 * getResources().getDisplayMetrics().density);
        page.setPadding(space, space, space, space);
        page.addView(line(title, 22, Color.WHITE));
        page.addView(line(text, 16, Color.rgb(169, 182, 208)));
        if (action != null) {
            Button button = new Button(this);
            button.setText(action);
            button.setOnClickListener(onAction);
            page.addView(button, new LinearLayout.LayoutParams(-2, -2));
        }
        root.removeAllViews();
        root.addView(page, new FrameLayout.LayoutParams(-1, -1));
    }

    private TextView line(String text, int size, int color) {
        TextView view = new TextView(this);
        view.setText(text);
        view.setTextSize(size);
        view.setTextColor(color);
        view.setGravity(Gravity.CENTER);
        view.setPadding(0, 0, 0, Math.round(16 * getResources().getDisplayMetrics().density));
        return view;
    }

    private void openStore(String name) {
        if (!open(new Intent(Intent.ACTION_VIEW, Uri.parse("market://details?id=" + name)))) open(new Intent(Settings.ACTION_SETTINGS));
    }

    private boolean open(Intent intent) {
        try {
            startActivity(intent);
            return true;
        } catch (ActivityNotFoundException error) {
            return false;
        }
    }
}
