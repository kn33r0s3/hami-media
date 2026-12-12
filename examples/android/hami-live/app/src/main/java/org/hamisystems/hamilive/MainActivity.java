package org.hamisystems.hamilive;

import android.Manifest;
import android.app.Activity;
import android.content.pm.PackageManager;
import android.graphics.Color;
import android.net.Uri;
import android.os.Bundle;
import android.view.ViewGroup;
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
import android.widget.TextView;
import android.widget.Toast;
import org.json.JSONObject;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;

public final class MainActivity extends Activity {
    private static final int MEDIA_PERMISSIONS = 4102;
    private EditText server, room, participant, displayName;
    private WebView web;
    private String trustedOrigin;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().setStatusBarColor(Color.rgb(10, 16, 32));
        getWindow().setNavigationBarColor(Color.rgb(10, 16, 32));
        showHome();
    }

    private void showHome() {
        closeWeb();
        LinearLayout page = new LinearLayout(this);
        page.setOrientation(LinearLayout.VERTICAL);
        page.setPadding(dp(22), dp(34), dp(22), dp(24));
        page.setBackgroundColor(Color.rgb(10, 16, 32));

        TextView eyebrow = label("HAMI SYSTEMS  /  ANDROID CLIENT", 11, 0xff9aafd8);
        TextView title = label("Hami Live", 34, Color.WHITE);
        TextView intro = label("Live camera publishing and viewing powered by the Hami-media SDK and SFU.", 15, 0xffc5cde0);
        page.addView(eyebrow);
        page.addView(title);
        page.addView(intro, margin(0, dp(6), 0, dp(22)));

        server = field(page, "Hami server HTTPS origin", "https://media.example.com");
        room = field(page, "Room", "demo");
        participant = field(page, "Participant ID", "android-user");
        displayName = field(page, "Display name", "Android viewer");

        TextView caution = label("Use a public HTTPS Hami endpoint with a reachable ICE UDP range. A health check or HTTPS-only tunnel does not prove WebRTC media works. TURN may be needed on restrictive networks. Tokens are issued by your trusted backend; never put HMAC/admin keys in this app.", 12, 0xffffdca0);
        page.addView(caution, margin(0, dp(18), 0, dp(12)));
        Button open = button("OPEN HAMI LIVE");
        page.addView(open, margin(0, dp(10), 0, 0));
        open.setOnClickListener(v -> startClient());
        TextView foot = label("Hami Live  •  HamiClient browser SDK  •  foreground demo", 11, 0xff7888a8);
        page.addView(foot, margin(0, dp(24), 0, 0));
        setContentView(page);
    }

    private EditText field(LinearLayout parent, String title, String hint) {
        parent.addView(label(title, 12, 0xffb7c4dd), margin(0, dp(12), 0, dp(5)));
        EditText edit = new EditText(this);
        edit.setSingleLine(true);
        edit.setTextSize(15);
        edit.setTextColor(Color.WHITE);
        edit.setHintTextColor(0xff71809e);
        edit.setHint(hint);
        edit.setPadding(dp(12), dp(8), dp(12), dp(8));
        edit.setBackgroundColor(0xff101a30);
        parent.addView(edit, new LinearLayout.LayoutParams(-1, dp(48)));
        return edit;
    }

    private void startClient() {
        Uri parsed = Uri.parse(server.getText().toString().trim());
        if (!"https".equalsIgnoreCase(parsed.getScheme()) || parsed.getHost() == null ||
            parsed.getUserInfo() != null || parsed.getQuery() != null || parsed.getFragment() != null ||
            (parsed.getPath() != null && !parsed.getPath().isEmpty() && !"/".equals(parsed.getPath()))) {
            toast("Enter only the Hami HTTPS origin, e.g. https://media.example.com");
            return;
        }
        if (room.getText().toString().trim().isEmpty() || participant.getText().toString().trim().isEmpty()) {
            toast("Room and participant ID are required.");
            return;
        }
        trustedOrigin = "https://" + parsed.getAuthority();
        if (checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED ||
            checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(new String[]{Manifest.permission.CAMERA, Manifest.permission.RECORD_AUDIO}, MEDIA_PERMISSIONS);
            return;
        }
        launchWeb();
    }

    @Override public void onRequestPermissionsResult(int code, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(code, permissions, results);
        if (code == MEDIA_PERMISSIONS) {
            boolean granted = results.length == 2 &&
                results[0] == PackageManager.PERMISSION_GRANTED &&
                results[1] == PackageManager.PERMISSION_GRANTED;
            if (granted) launchWeb(); else toast("Camera and microphone permissions are required to go live.");
        }
    }

    private void launchWeb() {
        try {
            String html = readAsset("index.html");
            String sdk = readAsset("hami.js");
            JSONObject config = new JSONObject();
            config.put("serverUrl", trustedOrigin);
            config.put("room", room.getText().toString().trim());
            config.put("participantId", participant.getText().toString().trim());
            config.put("displayName", displayName.getText().toString().trim());
            String bootstrap = "<script>window.__HAMI_LIVE_CONFIG__=" + config + ";</script>";
            html = html.replace("<!-- HAMI_LIVE_BOOTSTRAP -->", bootstrap);
            html = html.replace("<!-- HAMI_LIVE_SDK -->", "<script>" + sdk + "</script>");
            showWeb(html);
        } catch (Exception e) {
            toast("Could not load bundled HamiClient assets: " + e.getMessage());
        }
    }

    private void showWeb(String html) {
        LinearLayout shell = new LinearLayout(this);
        shell.setOrientation(LinearLayout.VERTICAL);
        shell.setBackgroundColor(0xff0a1020);
        TextView bar = label("‹   Hami Live", 16, Color.WHITE);
        bar.setPadding(dp(14), dp(12), dp(14), dp(12));
        bar.setBackgroundColor(0xff0f182b);
        bar.setOnClickListener(v -> returnHomeAfterHamiLeave());
        shell.addView(bar, new LinearLayout.LayoutParams(-1, dp(52)));

        web = new WebView(this);
        WebSettings settings = web.getSettings();
        settings.setJavaScriptEnabled(true);
        settings.setDomStorageEnabled(false);
        settings.setMediaPlaybackRequiresUserGesture(false);
        settings.setAllowFileAccess(false);
        settings.setAllowContentAccess(false);
        settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
        settings.setJavaScriptCanOpenWindowsAutomatically(false);
        web.addJavascriptInterface(new NativeBridge(), "HamiNative");
        web.setWebViewClient(new WebViewClient() {
            @Override public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest request) {
                Uri uri = request.getUrl();
                return !sameOrigin(uri);
            }
        });
        web.setWebChromeClient(new WebChromeClient() {
            @Override public void onPermissionRequest(PermissionRequest request) {
                runOnUiThread(() -> {
                    if (!sameOrigin(Uri.parse(request.getOrigin().toString())) ||
                        checkSelfPermission(Manifest.permission.CAMERA) != PackageManager.PERMISSION_GRANTED ||
                        checkSelfPermission(Manifest.permission.RECORD_AUDIO) != PackageManager.PERMISSION_GRANTED) {
                        request.deny();
                        return;
                    }
                    for (String resource : request.getResources()) {
                        if (!PermissionRequest.RESOURCE_VIDEO_CAPTURE.equals(resource) &&
                            !PermissionRequest.RESOURCE_AUDIO_CAPTURE.equals(resource)) {
                            request.deny();
                            return;
                        }
                    }
                    request.grant(request.getResources());
                });
            }
        });
        shell.addView(web, new LinearLayout.LayoutParams(-1, 0, 1));
        setContentView(shell);
        web.loadDataWithBaseURL(trustedOrigin + "/", html, "text/html", "UTF-8", null);
    }

    private void returnHomeAfterHamiLeave() {
        if (web == null) {
            showHome();
            return;
        }
        web.evaluateJavascript(
            "if (window.HamiLiveLeave) { window.HamiLiveLeave(); } " +
            "else if (window.HamiNative) { window.HamiNative.onLeave(); }",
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
        try (InputStream in = getAssets().open(name); ByteArrayOutputStream out = new ByteArrayOutputStream()) {
            byte[] buffer = new byte[8192];
            int n;
            while ((n = in.read(buffer)) != -1) out.write(buffer, 0, n);
            return out.toString(StandardCharsets.UTF_8.name());
        }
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
        if (web != null) {
            web.stopLoading();
            web.removeJavascriptInterface("HamiNative");
            web.loadUrl("about:blank");
            web.removeAllViews();
            web.destroy();
            web = null;
        }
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
        b.setTextColor(Color.WHITE);
        b.setBackgroundTintList(android.content.res.ColorStateList.valueOf(0xff627fff));
        return b;
    }

    private LinearLayout.LayoutParams margin(int left, int top, int right, int bottom) {
        LinearLayout.LayoutParams p = new LinearLayout.LayoutParams(-1, -2);
        p.setMargins(left, top, right, bottom);
        return p;
    }

    private int dp(int value) { return Math.round(value * getResources().getDisplayMetrics().density); }
    private void toast(String message) { Toast.makeText(this, message, Toast.LENGTH_LONG).show(); }
}
