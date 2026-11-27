# Free large-audience live stream

## The practical no-extra-CDN-bill option

Use OBS on the Mac to send **one** stream to YouTube Live. YouTube handles
packaging and viewer delivery, so the Mac uploads one contribution stream
instead of forwarding a WebRTC copy to each viewer.

This is a separate workflow from Hami: the current Hami browser SFU does not
send an outbound stream to YouTube, and it advertises loopback-only ICE
candidates. Use OBS as the broadcaster and YouTube as the viewer platform.
Hami's chat, tokens, and viewer page are not part of this path.
This workflow distributes one finished broadcast; if multiple people need to
contribute at once, mix their feeds into one OBS program or use a separate
platform/live input for each stream.

## Set it up

1. Sign in to the YouTube channel that will own the stream. The channel must
   be verified, have no live-streaming restrictions in the past 90 days, and
   meet YouTube's age requirement (16+). Enabling live streaming for the first
   time can take up to 24 hours.
2. On the Mac, install OBS Studio. Add the camera/microphone or scene you want
   to stream.
3. In YouTube Studio, choose **Create → Go live**, then schedule or create a
   stream. Choose **Unlisted** if you want people with the URL to find it
   without listing it publicly. Unlisted is not private: anyone with the link
   can watch and re-share it.
4. In OBS, open **Settings → Stream**, choose YouTube (or YouTube - RTMPS),
   and connect the channel using OBS's account connection. Alternatively,
   copy YouTube's stream key into OBS. Keep that key private: it allows
   someone to broadcast to your channel.
5. Start the stream in OBS. Wait for YouTube Studio's preview/health check,
   then click **Go live** in YouTube Studio if it has not started
   automatically.
6. Copy the YouTube watch URL and send it to viewers. They watch through
   YouTube's servers; they do not connect to your Mac.

## What “free” means here

There is no Cloudflare Stream, CDN, or Hami hosting charge in this workflow.
YouTube provides distribution under its own service, eligibility limits,
policies, and terms; it may show ads or otherwise control playback. Check the
current channel and live-stream requirements before an event. Viewers need
internet access, and the Mac still needs enough upload bandwidth for **one**
outgoing encoder feed. This is free-to-use platform distribution, not
unlimited private infrastructure and not a guarantee of any specific viewer
capacity.

This is standard live video, not Hami's interactive WebRTC. Expect platform
playback delay; it is not suitable for a sub-second two-way conversation.
YouTube provides the audience player and chat, not Hami's room features.

## If you need Hami's own viewer experience

The current Hami server sends each WebRTC viewer a separate media copy. There
is no zero-cost switch that turns it into CDN delivery. A free-tier provider
may help for a small test but has quotas and can change or stop the service.
For a genuinely free self-hosted option, the Mac can package and serve HLS
segments itself, but every viewer still consumes the Mac's upload bandwidth;
it does not solve large-audience egress.

For official setup details, see YouTube's [live streaming requirements and
methods](https://support.google.com/youtube/answer/2474026),
[encoder setup](https://support.google.com/youtube/answer/2907883), and OBS's
[quick start guide](https://obsproject.com/kb/quick-start-guide).
