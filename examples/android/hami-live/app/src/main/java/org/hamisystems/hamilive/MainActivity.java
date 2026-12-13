package org.hamisystems.hamilive;

import android.Manifest;
import android.app.Activity;
import android.content.pm.PackageManager;
import android.graphics.Color;
import android.graphics.drawable.GradientDrawable;
import android.net.Uri;
import android.os.Bundle;
import android.text.InputFilter;
import android.text.InputType;
import android.util.Base64;
import android.view.Gravity;
import android.webkit.JavascriptInterface;
import android.webkit.PermissionRequest;
import android.webkit.WebChromeClient;
import android.webkit.WebResourceRequest;
import android.webkit.WebSettings;
import android.webkit.WebView;
import android.webkit.WebViewClient;
import android.widget.Button;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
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
    private static final int LINE = Color.rgb(43, 61, 91);
    private static final int ACCENT = Color.rgb(112, 143, 255);

    private EditText server;
    private EditText room;
    private EditText participant;
    private EditText displayName;
    private EditText tokenIssuer;
    private EditText appSessionToken;
    private WebView web;
    private String trustedOrigin;
    private PermissionRequest pendingMediaPermission;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().setStatusBarColor(BG);
        getWindow().setNavigationBarColor(BG);
        WebView.setWebContentsDebuggingEnabled(false);
        showHome();
    }

    private void showHome() {
        closeWeb();

        ScrollView scroll = new ScrollView(this);
        scroll.setFillViewport(true);
        scroll.setBackgroundColor(BG);

        LinearLayout page = new LinearLayout(this);
        page.setOrientation(LinearLayout.VERTICAL);
        page.setPadding(dp(22), dp(30), dp(22), dp(30));
        scroll.addView(page);

        LinearLayout brandRow = new LinearLayout(this);
        brandRow.setGravity(Gravity.CENTER_VERTICAL);
        TextView mark = label("H", 19, Color.WHITE);
        mark.setGravity(Gravity.CENTER);
        mark.setBackground(rounded(ACCENT, dp(13), 0));
        brandRow.addView(mark, new LinearLayout.LayoutParams(dp(42), dp(42)));
        LinearLayout brandText = new LinearLayout(this);
        brandText.setOrientation(LinearLayout.VERTICAL);
        brandText.setPadding(dp(12), 0, 0, 0);
        brandText.addView(label("HAMI SYSTEMS", 10, 0xff91a6cf));
        brandText.addView(label("LIVE", 15, Color.WHITE));
        brandRow.addView(brandText);
        page.addView(brandRow);

        TextView title = label("Your live space.", 32, Color.WHITE);
        title.setTypeface(null, android.graphics.Typeface.BOLD);
        page.addView(title, margin(0, dp(28), 0, dp(5)));
        TextView intro = label(
            "Go live or watch a room using Hami Media. Your app keeps account identity; Hami handles the media session.",
            14, 0xffb5c2da);
        intro.setLineSpacing(dp(3), 1.0f);
        page.addView(intro, margin(0, 0, 0, dp(22)));

        LinearLayout card = new LinearLayout(this);
        card.setOrientation(LinearLayout.VERTICAL);
        card.setPadding(dp(17), dp(17), dp(17), dp(18));
        card.setBackground(rounded(PANEL, dp(18), dp(1)));
        page.addView(card);

        TextView section = label("CONNECTION", 10, 0xff9bb0d8);
        section.setTypeface(null, android.graphics.Typeface.BOLD);
        card.addView(section);
        TextView cardTitle = label("Connect to your Hami server", 19, Color.WHITE);
        cardTitle.setTypeface(null, android.graphics.Typeface.BOLD);
        card.addView(cardTitle, margin(0, dp(5), 0, dp(3)));
        card.addView(label("Use the HTTPS origin of your deployed Hami Media server.", 12, 0xffa9b7d1),
            margin(0, 0, 0, dp(9)));

        server = field(card, "Hami server origin", "https://media.example.com",
            InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI, 220);
        room = field(card, "Room", "demo", InputType.TYPE_CLASS_TEXT, 128);
        participant = field(card, "Participant ID", "your-app-user-id", InputType.TYPE_CLASS_TEXT, 128);
        displayName = field(card, "Display name", "Your display name",
            InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_WORDS, 80);

        TextView backendTitle = label("OPTIONAL APP AUTH INTEGRATION", 10, 0xff9bb0d8);
        backendTitle.setTypeface(null, android.graphics.Typeface.BOLD);
        card.addView(backendTitle, margin(0, dp(22), 0, dp(4)));
        card.addView(label(
            "Connect your own signed-in app session and token endpoint. Without these fields, the demo asks for a Hami token directly.",
            12, 0xffa9b7d1), margin(0, 0, 0, dp(6)));
        tokenIssuer = field(card, "App Hami-token endpoint (optional)", "https://app.example.com/api/hami-token",
            InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI, 300);
        appSessionToken = field(card, "App session token (optional)", "Session token from your app login",
            InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD, 8192);

        TextView trust = label(
            "Never enter HAMI_SFU_HMAC_KEY or HAMI_ADMIN_KEY here. Your app backend must authenticate the user and mint short-lived room/subject/role-scoped Hami tokens.",
            12, 0xffffd99a);
        trust.setLineSpacing(dp(3), 1.0f);
        card.addView(trust, margin(0, dp(17), 0, dp(14)));

        Button open = button("OPEN HAMI LIVE");
        card.addView(open, new LinearLayout.LayoutParams(-1, dp(52)));
        open.setOnClickListener(v -> startClient());

        TextView foot = label("HamiClient SDK  •  Android WebView  •  foreground demo", 11, 0xff7183a4);
        foot.setGravity(Gravity.CENTER);
        page.addView(foot, margin(0, dp(23), 0, 0));
        setContentView(scroll);
    }

    private EditText field(LinearLayout parent, String title, String hint, int inputType, int maxLength) {
        TextView caption = label(title, 12, 0xffb8c6df);
        caption.setTypeface(null, android.graphics.Typeface.BOLD);
        parent.addView(caption, margin(0, dp(12), 0, dp(5)));

        EditText edit = new EditText(this);
        edit.setSingleLine(true);
        edit.setTextSize(14);
        edit.setTextColor(Color.WHITE);
        edit.setHintTextColor(0xff7485a5);
        edit.setHint(hint);
        edit.setInputType(inputType);
        edit.setPadding(dp(13), dp(9), dp(13), dp(9));
        edit.setBackground(rounded(0xff0d1729, dp(11), dp(1)));
        edit.setFilters(new InputFilter[]{new InputFilter.LengthFilter(maxLength)});
        parent.addView(edit, new LinearLayout.LayoutParams(-1, dp(48)));
        return edit;
    }

    private void startClient() {
        String serverValue = server.getText().toString().trim();
        Uri serverUri = Uri.parse(serverValue);
        if (!isHttpsUri(serverUri) || hasNonRootPath(serverUri) ||
            serverUri.getQuery() != null || serverUri.getFragment() != null) {
            toast("Enter only the Hami HTTPS origin, e.g. https://media.example.com");
            return;
        }

        String roomValue = room.getText().toString().trim();
        String participantValue = participant.getText().toString().trim();
        String displayValue = displayName.getText().toString().trim();
        if (roomValue.isEmpty() || participantValue.isEmpty()) {
            toast("Room and participant ID are required.");
            return;
        }
        if (containsControlCharacters(roomValue) || containsControlCharacters(participantValue) ||
            containsControlCharacters(displayValue)) {
            toast("Room, participant and display name cannot contain control characters.");
            return;
        }

        String issuerValue = tokenIssuer.getText().toString().trim();
        String sessionValue = appSessionToken.getText().toString().trim();
        if (issuerValue.isEmpty() != sessionValue.isEmpty()) {
            toast("Enter both the app token endpoint and app session token, or leave both empty.");
            return;
        }
        if (!issuerValue.isEmpty()) {
            Uri issuerUri = Uri.parse(issuerValue);
            if (!isHttpsUri(issuerUri) || issuerUri.getQuery() != null || issuerUri.getFragment() != null) {
                toast("The app token endpoint must be a valid HTTPS URL without query or fragment.");
                return;
            }
        }

        trustedOrigin = "https://" + serverUri.getAuthority();
        launchWeb(roomValue, participantValue,
            displayValue.isEmpty() ? participantValue : displayValue,
            issuerValue, sessionValue);
    }

    private boolean isHttpsUri(Uri uri) {
        if (uri == null || !"https".equalsIgnoreCase(uri.getScheme()) ||
            uri.getHost() == null || uri.getUserInfo() != null) return false;
        int port = uri.getPort();
        return port == -1 || (port >= 1 && port <= 65535);
    }

    private boolean hasNonRootPath(Uri uri) {
        String path = uri.getPath();
        return path != null && !path.isEmpty() && !"/".equals(path);
    }

    private boolean containsControlCharacters(String value) {
        for (int i = 0; i < value.length(); i++) {
            if (Character.isISOControl(value.charAt(i))) return true;
        }
        return false;
    }

    private void launchWeb(String roomValue, String participantValue, String displayValue,
                           String issuerValue, String sessionValue) {
        try {
            String html = readAsset("index.html");
            String sdk = readAsset("hami-live-sdk.js");
            JSONObject config = new JSONObject();
            config.put("serverUrl", trustedOrigin);
            config.put("room", roomValue);
            config.put("participantId", participantValue);
            config.put("displayName", displayValue);
            config.put("tokenIssuerUrl", issuerValue);
            config.put("appSessionToken", sessionValue);

            // Base64 keeps user-controlled values out of executable JavaScript source.
            String configBase64 = Base64.encodeToString(
                config.toString().getBytes(StandardCharsets.UTF_8), Base64.NO_WRAP);
            String bootstrap = "<script>window.__HAMI_LIVE_CONFIG__=JSON.parse(atob('" +
                configBase64 + "'));</script>";
            String safeSdk = sdk.replace("</script", "<\\/script");
            html = html.replace("<!-- HAMI_LIVE_BOOTSTRAP -->", bootstrap);
            html = html.replace("<!-- HAMI_LIVE_SDK -->", "<script>" + safeSdk + "</script>");
            showWeb(html);
        } catch (Exception e) {
            toast("Could not prepare the Hami client: " + safeMessage(e));
        }
    }

    private void showWeb(String html) {
        LinearLayout shell = new LinearLayout(this);
        shell.setOrientation(LinearLayout.VERTICAL);
        shell.setBackgroundColor(BG);

        TextView bar = label("‹    HAMI LIVE", 14, Color.WHITE);
        bar.setTypeface(null, android.graphics.Typeface.BOLD);
        bar.setPadding(dp(18), dp(13), dp(18), dp(13));
        bar.setBackgroundColor(0xff0e192b);
        bar.setOnClickListener(v -> returnHomeAfterHamiLeave());
        shell.addView(bar, new LinearLayout.LayoutParams(-1, dp(52)));

        web = new WebView(this);
        WebSettings settings = web.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(false);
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
            try {
                request.grant(request.getResources());
            } catch (IllegalStateException e) {
                request.deny();
            }
        } else {
            request.deny();
            toast("Camera and microphone access was not granted.");
        }
    }

    private void returnHomeAfterHamiLeave() {
        if (web == null) {
            showHome();
            return;
        }
        web.evaluateJavascript(
            "(async function(){if(window.HamiLiveLeave){await window.HamiLiveLeave();}" +
            "else if(window.HamiNative){window.HamiNative.onLeave();}})();",
            null
        );
    }

    private boolean sameOrigin(Uri uri) {
        if (uri == null || trustedOrigin == null || !"https".equalsIgnoreCase(uri.getScheme())) return false;
        Uri base = Uri.parse(trustedOrigin);
        return base.getHost() != null && base.getHost().equalsIgnoreCase(uri.getHost()) &&
            base.getPort() == uri.getPort();
    }

    private String readAsset(String name) throws Exception {
        try (InputStream in = getAssets().open(name);
             ByteArrayOutputStream out = new ByteArrayOutputStream()) {
            byte[] buffer = new byte[8192];
            int n;
            while ((n = in.read(buffer)) != -1) out.write(buffer, 0, n);
            return out.toString(StandardCharsets.UTF_8.name());
        }
    }

    private String safeMessage(Exception error) {
        String value = error.getMessage();
        if (value == null) return "unknown error";
        return value.replaceAll("[\\\\r\\\\n\\\\t]", " ");
    }

    private final class NativeBridge {
        @JavascriptInterface public void onLeave() {
            runOnUiThread(() -> {
                closeWeb();
                showHome();
                toast("Hami media session closed.");
            });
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
        if (web != null) returnHomeAfterHamiLeave(); else super.onBackPressed();
    }

    private TextView label(String value, int size, int color) {
        TextView view = new TextView(this);
        view.setText(value);
        view.setTextSize(size);
        view.setTextColor(color);
        return view;
    }

    private Button button(String value) {
        Button b = new Button(this);
        b.setText(value);
        b.setTextSize(14);
        b.setAllCaps(false);
        b.setTypeface(null, android.graphics.Typeface.BOLD);
        b.setTextColor(Color.WHITE);
        b.setBackground(rounded(ACCENT, dp(13), 0));
        return b;
    }

    private GradientDrawable rounded(int color, int radius, int strokeWidth) {
        GradientDrawable drawable = new GradientDrawable();
        drawable.setColor(color);
        drawable.setCornerRadius(radius);
        if (strokeWidth > 0) drawable.setStroke(strokeWidth, LINE);
        return drawable;
    }

    private LinearLayout.LayoutParams margin(int left, int top, int right, int bottom) {
        LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2);
        p.setMargins(left, top, right, bottom);
        return p;
    }

    private int dp(int value) {
        return Math.round(value * getResources().getDisplayMetrics().density);
    }

    private void toast(String message) {
        Toast.makeText(this, message, Toast.LENGTH_LONG).show();
    }
}
