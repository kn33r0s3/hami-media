package org.hamisystems.hamilive;

import android.Manifest;
import android.app.Activity;
import android.content.pm.PackageManager;
import android.graphics.Color;
import android.net.Uri;
import android.os.Bundle;
import android.util.Base64;
import android.view.Gravity;
import android.webkit.JavascriptInterface;
import android.webkit.PermissionRequest;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.LinearLayout;
import android.widget.TextView;
import android.widget.Toast;

import org.json.JSONObject;

import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.List;

public final class MainActivity extends Activity {
    private static final int MEDIA_PERMISSIONS = 4102;
    private static final int BG = Color.rgb(8, 14, 27);
    private static final int PANEL = Color.rgb(18, 29, 50);

    private WebView web;
    private String trustedOrigin;
    private PermissionRequest pendingMediaPermission;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().setStatusBarColor(BG);
        getWindow().setNavigationBarColor(BG);
        WebView.setWebContentsDebuggingEnabled(false);
        trustedOrigin = configuredOrigin();
        if (trustedOrigin == null) {
            showBuildConfigurationRequired();
            return;
        }
        launchHamiLive();
    }

    private String configuredOrigin() {
        String value = BuildConfig.HAMI_LIVE_API_ORIGIN;
        if (value == null || value.trim().isEmpty()) return null;
        Uri uri = Uri.parse(value.trim());
        if (!isTrustedHTTPSOrigin(uri) && !isDebugLoopbackOrigin(uri)) return null;
        String path = uri.getPath();
        if (path != null && !path.isEmpty() && !"/".equals(path)) return null;
        if (uri.getQuery() != null || uri.getFragment() != null) return null;
        return uri.getScheme().toLowerCase() + "://" + uri.getAuthority();
    }

    // Debug builds may point at a developer machine (emulator host
    // loopback 10.0.2.2 or localhost) over plain HTTP. Release builds
    // remain HTTPS-only.
    private boolean isDebugLoopbackOrigin(Uri uri) {
        if (!BuildConfig.DEBUG || uri == null || !"http".equalsIgnoreCase(uri.getScheme())) return false;
        String host = uri.getHost();
        return "10.0.2.2".equalsIgnoreCase(host) || "localhost".equalsIgnoreCase(host) || "127.0.0.1".equalsIgnoreCase(host);
    }

    private boolean isTrustedHTTPSOrigin(Uri uri) {
        if (uri == null || !"https".equalsIgnoreCase(uri.getScheme()) ||
            uri.getHost() == null || uri.getUserInfo() != null) return false;
        int port = uri.getPort();
        return port == -1 || (port >= 1 && port <= 65535);
    }

    private void showBuildConfigurationRequired() {
        LinearLayout page = new LinearLayout(this);
        page.setOrientation(LinearLayout.VERTICAL);
        page.setGravity(Gravity.CENTER_VERTICAL);
        page.setPadding(dp(28), dp(36), dp(28), dp(36));
        page.setBackgroundColor(BG);

        TextView brand = label("HAMI SYSTEMS  ·  HAMI LIVE", 12, 0xff91a6cf);
        brand.setGravity(Gravity.CENTER);
        page.addView(brand, margin(0, 0, 0, dp(20)));

        TextView title = label("Your live space.", 30, Color.WHITE);
        title.setGravity(Gravity.CENTER);
        title.setTypeface(null, android.graphics.Typeface.BOLD);
        page.addView(title, margin(0, 0, 0, dp(10)));

        TextView message = label(
            "This Hami Live build has not been connected to its app service. The app operator configures this once when building the app. Customers never enter server addresses or media tokens.",
            14, 0xffb5c2da);
        message.setGravity(Gravity.CENTER);
        message.setLineSpacing(dp(4), 1.0f);
        page.addView(message, margin(0, 0, 0, dp(18)));

        TextView instruction = label(
            "Developer build setting: hamiLiveApiOrigin (HTTPS app backend origin).",
            11, 0xff8fa4c8);
        instruction.setGravity(Gravity.CENTER);
        page.addView(instruction);
        setContentView(page);
    }

    private void launchHamiLive() {
        try {
            String html = readAsset("index.html");
            String sdk = readAsset("hami-live-sdk.js");

            JSONObject config = new JSONObject();
            config.put("apiBaseUrl", trustedOrigin);
            config.put("mediaBasePath", "/media");
            String encoded = Base64.encodeToString(
                config.toString().getBytes(StandardCharsets.UTF_8), Base64.NO_WRAP);

            String bootstrap = "<script>window.__HAMI_LIVE_CONFIG__=JSON.parse(atob('" +
                encoded + "'));</script>";
            String safeSdk = sdk.replace("</script", "<\\/script");
            html = html.replace("<!-- HAMI_LIVE_BOOTSTRAP -->", bootstrap);
            html = html.replace("<!-- HAMI_LIVE_SDK -->", "<script>" + safeSdk + "</script>");
            showWeb(html);
        } catch (Exception error) {
            showBuildConfigurationRequired();
            toast("Could not prepare Hami Live: " + safeMessage(error));
        }
    }

    private void showWeb(String html) {
        LinearLayout shell = new LinearLayout(this);
        shell.setOrientation(LinearLayout.VERTICAL);
        shell.setBackgroundColor(BG);

        TextView bar = label("HAMI LIVE", 13, Color.WHITE);
        bar.setTypeface(null, android.graphics.Typeface.BOLD);
        bar.setPadding(dp(18), dp(13), dp(18), dp(13));
        bar.setBackgroundColor(0xff0e192b);
        shell.addView(bar, new LinearLayout.LayoutParams(-1, dp(48)));

        web = new WebView(this);
        WebSettings settings = web.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(true);
        settings.setDatabaseEnabled(false);
        settings.setMediaPlaybackRequiresUserGesture(false);
        settings.setAllowFileAccess(false);
        settings.setAllowContentAccess(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        settings.setJavaScriptCanOpenWindowsAutomatically(false);
        settings.setSafeBrowsingEnabled(true);
        web.addJavascriptInterface(new NativeBridge(), "HamiNative");
        web.setWebViewClient(new WebViewClient() {
            @Override public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                return !sameOrigin(request.getUrl());
            }

            @Override public boolean shouldOverrideUrlLoading(WebView view, String url) {
                return !sameOrigin(Uri.parse(url));
            }
        });
        web.setWebChromeClient(new WebChromeClient() {
            @Override public void onPermissionRequest(PermissionRequest request) {
                requestMediaPermission(request);
            }

            @Override public void onPermissionRequestCanceled(PermissionRequest request) {
                if (pendingMediaPermission == request) pendingMediaPermission = null;
            }
        });

        shell.addView(web, new LinearLayout.LayoutParams(-1, 0, 1));
        setContentView(shell);
        web.loadDataWithBaseURL(trustedOrigin + "/", html, "text/html", "UTF-8", null);
    }

    private void requestMediaPermission(PermissionRequest request) {
        runOnUiThread(() -> {
            if (request == null || !sameOrigin(Uri.parse(request.getOrigin().toString()))) {
                if (request != null) request.deny();
                return;
            }
            boolean needsCamera = false;
            boolean needsMicrophone = false;
            String[] resources = request.getResources();
            if (resources == null || resources.length == 0) {
                request.deny();
                return;
            }
            for (String resource : resources) {
                if (PermissionRequest.RESOURCE_VIDEO_CAPTURE.equals(resource)) {
                    needsCamera = true;
                } else if (PermissionRequest.RESOURCE_AUDIO_CAPTURE.equals(resource)) {
                    needsMicrophone = true;
                } else {
                    request.deny();
                    return;
                }
            }

            List<String> missing = new ArrayList<>();
            if (needsCamera && checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED) {
                missing.add(Manifest.permission.CAMERA);
            }
            if (needsMicrophone && checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
                missing.add(Manifest.permission.RECORD_AUDIO);
            }
            if (missing.isEmpty()) {
                request.grant(resources);
                return;
            }
            if (pendingMediaPermission != null) {
                try { pendingMediaPermission.deny(); } catch (IllegalStateException ignored) { }
            }
            pendingMediaPermission = request;
            requestPermissions(missing.toArray(new String[0]), MEDIA_PERMISSIONS);
        });
    }

    @Override public void onRequestPermissionsResult(int code, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(code, permissions, results);
        if (code != MEDIA_PERMISSIONS) return;
        PermissionRequest request = pendingMediaPermission;
        pendingMediaPermission = null;
        if (request == null) return;
        boolean granted = true;
        for (int i = 0; i < permissions.length; i++) {
            if (i >= results.length || results[i] != PackageManager.PERMISSION_GRANTED) {
                granted = false;
                break;
            }
        }
        if (granted) {
            try { request.grant(request.getResources()); }
            catch (IllegalStateException error) { request.deny(); }
        } else {
            request.deny();
            toast("Camera and microphone access was not granted.");
        }
    }

    private boolean sameOrigin(Uri uri) {
        if (uri == null || trustedOrigin == null) return false;
        Uri base = Uri.parse(trustedOrigin);
        String scheme = uri.getScheme();
        if (scheme == null || !scheme.equalsIgnoreCase(base.getScheme())) return false;
        if (!"https".equalsIgnoreCase(scheme) && !isDebugLoopbackOrigin(uri)) return false;
        return base.getHost() != null && base.getHost().equalsIgnoreCase(uri.getHost()) &&
            effectivePort(base) == effectivePort(uri);
    }

    private int effectivePort(Uri uri) {
        if (uri.getPort() != -1) return uri.getPort();
        return "http".equalsIgnoreCase(uri.getScheme()) ? 80 : 443;
    }

    private String readAsset(String name) throws Exception {
        try (InputStream input = getAssets().open(name);
             ByteArrayOutputStream output = new ByteArrayOutputStream()) {
            byte[] buffer = new byte[8192];
            int count;
            while ((count = input.read(buffer)) != -1) output.write(buffer, 0, count);
            return output.toString(StandardCharsets.UTF_8.name());
        }
    }

    private String safeMessage(Exception error) {
        String value = error.getMessage();
        return value == null ? "unknown error" : value.replaceAll("[\\r\\n\\t]", " ");
    }

    private final class NativeBridge {
        @JavascriptInterface public void onLeave() {
            runOnUiThread(() -> toast("Hami media session closed."));
        }
    }

    private void closeWeb() {
        if (pendingMediaPermission != null) {
            try { pendingMediaPermission.deny(); } catch (IllegalStateException ignored) { }
            pendingMediaPermission = null;
        }
        if (web != null) {
            WebView current = web;
            web = null;
            current.stopLoading();
            current.removeJavascriptInterface("HamiNative");
            current.loadUrl("about:blank");
            current.removeAllViews();
            current.destroy();
        }
    }

    @Override protected void onPause() {
        if (web != null) web.onPause();
        super.onPause();
    }

    @Override protected void onResume() {
        super.onResume();
        if (web != null) web.onResume();
    }

    @Override protected void onDestroy() {
        closeWeb();
        super.onDestroy();
    }

    @Override public void onBackPressed() {
        if (web != null) {
            web.evaluateJavascript(
                "(async function(){if(window.HamiLiveLeave){await window.HamiLiveLeave();}})();",
                null
            );
        } else {
            super.onBackPressed();
        }
    }

    private TextView label(String value, int size, int color) {
        TextView view = new TextView(this);
        view.setText(value);
        view.setTextSize(size);
        view.setTextColor(color);
        return view;
    }

    private LinearLayout.LayoutParams margin(int left, int top, int right, int bottom) {
        LinearLayout.LayoutParams params = new LinearLayout.LayoutParams(-1, -2);
        params.setMargins(left, top, right, bottom);
        return params;
    }

    private int dp(int value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    private void toast(String message) {
        Toast.makeText(this, message, Toast.LENGTH_LONG).show();
    }
}
