import HamiClient from 'hami-media-client';

// The Android WebView shell uses the same package entrypoint as any browser app.
// No second WebRTC client or copied SDK implementation is maintained here.
window.HamiClient = HamiClient;
