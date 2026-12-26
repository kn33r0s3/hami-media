export type HamiLayer = 'base' | 'middle' | 'top';

export interface HamiMemberTrack {
  id: string;
  kind: 'audio' | 'video' | string;
}
export interface HamiMember {
  id: string;
  name: string;
  room: string;
  joined_at: string;
  tracks: HamiMemberTrack[];
}
export interface HamiMembersResponse {
  members: HamiMember[];
}

/** A selected publisher-scoped media track returned with an onTrack event. */
export interface HamiSubscriptionTrack {
  publisherID: string;
  trackID: string;
  kind?: 'audio' | 'video';
}
export interface HamiPeersResponse {
  self: string;
  peers: Array<{ id: string; can_relay: boolean }>;
}
export interface HamiPublishResult {
  published: number;
  simulcast: boolean;
  renditions: HamiLayer[];
}
export interface HamiSubscribeResult {
  room: string;
  layer: HamiLayer | 'single';
  renditionDecision: unknown;
}

export interface HamiTokenRefreshContext {
  room: string;
  subject: string;
  role: 'publish' | 'subscribe' | 'relay' | 'publish|relay' | 'publish|subscribe';
  reason: 'expired' | 'unauthorized';
}

export interface HamiClientOptions {
  serverUrl: string;
  token: string;
  tokenProvider?: (context: HamiTokenRefreshContext) => string | Promise<string>;
  room: string;
  publisherID?: string;
  viewerID?: string;
  subscriberID?: string;
  displayName?: string;
  simulcast?: boolean;
  /** Send almost no audio packets while the microphone is silent (default false). Suits voice, not music. */
  opusDTX?: boolean;
  /**
   * Stop sending video that no viewer needs, and start again when one joins (default false). Each simulcast layer
   * counts on its own. Audio continues. publish() opens the room event stream if it is not open. A viewerID, if set,
   * must be the same as publisherID.
   */
  pauseUnwatched?: boolean;
  /**
   * Longest time in ms that a viewer may delay its video to wait for lost packets (default 250, maximum 1000, 0 turns
   * this off). The delay follows the round trip and ends after 30 seconds without a loss.
   */
  maxRepairDelayMs?: number;
  autoReconnect?: boolean;
  iceGatheringTimeoutMs?: number;
  /** Maximum duration for an individual Hami Media HTTP request (default 15000 ms, maximum 60000 ms). */
  requestTimeoutMs?: number;
  rtcConfiguration?: RTCConfiguration;
  pcFactory?: (configuration: RTCConfiguration) => RTCPeerConnection;
  fetchImpl?: typeof fetch;
  getUserMedia?: (constraints: MediaStreamConstraints) => Promise<MediaStream>;
  eventSourceFactory?: (url: string) => EventSource;
  viewerLeavePath?: string | false;
  /** The third argument is the negotiated transceiver MID; the fourth is the exact selected publisher-scoped track. */
  onTrack?: (
    track: MediaStreamTrack,
    streams: MediaStream[],
    mid: string | null,
    selectedTrack: HamiSubscriptionTrack | null
  ) => void;
  onConnectionState?: (state: RTCIceConnectionState) => void;
  onError?: (error: HamiError) => void;
  onMemberJoined?: (member: HamiMember) => void;
  onMemberLeft?: (member: { id: string }) => void;
  onChat?: (message: { id?: string; from: string; text: string; at: string }) => void;
  onPeerSignal?: (signal: HamiPeerSignal) => void;
}

export interface HamiPeerSignal {
  from: string;
  to?: string;
  signal_id: string;
  kind: 'offer' | 'answer';
  sdp: string;
}

export interface HamiError extends Error {
  /** For example `CONNECTION_FAILED` when the server accepted the session but media cannot connect. */
  code: string;
}
export interface HamiDignityTier {
  layer: HamiLayer | 'audio-poster';
  fps: number;
  audioKbps: number;
  posterThumbs: boolean;
  budgetKbps: number;
}
export declare class HamiClient {
  static readonly HamiClient: typeof HamiClient;
  static readonly HamiDirectPeer: typeof HamiDirectPeer;
  static readonly HamiLiveState: HamiLiveStateAPI;
  static readonly HamiPeerTree: HamiPeerTreeAPI;
  static readonly VERSION: string;
  static readonly LAYERS: readonly HamiLayer[];
  static scrubDetail(detail: unknown): string;
  static readonly HamiError: (code: string, message: string) => HamiError;
  static setH264CodecPreference(transceiver: RTCRtpTransceiver): void;
  static simulcastEncodingParameters(): RTCRtpEncodingParameters[];
  static dignityTier(input?: { downlinkKbps?: number }): HamiDignityTier;
  static shouldDiscardFrame(frameAgeMs: number, fps: number): boolean;

  constructor(options: HamiClientOptions);
  readonly serverUrl: string;
  readonly token: string;
  readonly room: string;
  publisherID: string;
  viewerID: string;
  subscriberID: string;
  displayName: string;
  simulcast: boolean;
  pc: RTCPeerConnection | null;
  publishPC: RTCPeerConnection | null;
  layer: HamiLayer | 'single';
  renditionDecision: unknown;

  publish(stream: MediaStream): Promise<HamiPublishResult>;
  replaceVideoTrack(track: MediaStreamTrack): Promise<{ replaced: true }>;
  subscribe(publisherID: string, trackID: string, options?: {
    layer?: HamiLayer;
    switching?: boolean;
  }): Promise<HamiSubscribeResult>;
  subscribeTracks(tracks: HamiSubscriptionTrack[], options?: {
    layer?: HamiLayer;
  }): Promise<HamiSubscribeResult>;
  join(): Promise<{ room: string; layer: HamiLayer | 'single' }>;
  muteAudio(muted: boolean): void;
  muteVideo(muted: boolean): void;
  shareScreen(): Promise<{ sharing: true }>;
  stopScreenShare(): Promise<void>;
  stopPublishing(): Promise<void>;
  connectEvents(room?: string): void;
  sendPeerSignal(to: string, signalID: string, kind: 'offer' | 'answer', sdp: string): Promise<unknown>;
  hasRole(role: string): boolean;
  getRTCConfiguration(): RTCConfiguration;
  sendChat(text: string): Promise<unknown>;
  getMembers(room?: string): Promise<HamiMembersResponse>;
  getPeers(room?: string): Promise<HamiPeersResponse>;
  /** Recreate the current subscription at a video rendition, preserving its selected tracks. */
  switchLayer(layer: HamiLayer): Promise<{ layer: HamiLayer | 'single'; switchMs: number }>;
  getState(): string;
  leave(): Promise<void>;
}

export interface HamiLiveStateFrame {
  epoch: number | bigint;
  sequence: number | bigint;
  capturedAtUnixNano?: number | bigint;
  kind: 1 | 2;
  payload: Uint8Array | ArrayBuffer | ArrayBufferView;
}
export interface HamiLiveStateValue {
  epoch: bigint;
  sequence: bigint;
  capturedAtUnixNano: bigint;
  kind: 1 | 2;
  payload: Uint8Array;
}
export type HamiLiveStateApplyResult = 'accepted' | 'ignored-stale' | 'need-snapshot';
export declare class HamiLiveStateReceiver {
  apply(frame: HamiLiveStateFrame): HamiLiveStateApplyResult;
  getState(): HamiLiveStateValue | null;
}
export interface HamiLiveStateAPI {
  readonly VERSION: number;
  readonly HEADER_SIZE: number;
  readonly MAX_PAYLOAD_BYTES: number;
  readonly KIND_SNAPSHOT: 1;
  readonly KIND_REPLACE: 2;
  encode(frame: HamiLiveStateFrame): ArrayBuffer;
  decode(input: Uint8Array | ArrayBuffer | ArrayBufferView): HamiLiveStateValue;
  Receiver: new () => HamiLiveStateReceiver;
  createReplaceableStateChannel(pc: RTCPeerConnection, label?: string): RTCDataChannel;
  sendState(channel: RTCDataChannel, frame: HamiLiveStateFrame): void;
  bindStateReceiver(channel: RTCDataChannel, receiver: HamiLiveStateReceiver, handlers?: {
    onState?: (state: HamiLiveStateValue) => void;
    onSnapshotRequest?: (epoch: bigint, sequence: bigint) => void;
    onError?: (error: Error) => void;
  }): void;
}
export declare const HamiLiveState: HamiLiveStateAPI;

export interface HamiPeerRosterEntry {
  id: string;
  can_relay: boolean;
}
export interface HamiPeerTreePlan {
  rootID: string;
  maxChildren: number;
  children: Record<string, string[]>;
  parentByPeer: Record<string, string>;
  fallback: string[];
}
export interface HamiPeerTreeAPI {
  planFanout(peers: HamiPeerRosterEntry[], rootID: string, maxChildren: number): HamiPeerTreePlan;
}
export declare const HamiPeerTree: HamiPeerTreeAPI;

export interface HamiDirectSession {
  id: string;
  peerID: string;
  pc: RTCPeerConnection;
  dataChannel: RTCDataChannel | null;
  receiver: HamiLiveStateReceiver;
  closed: boolean;
  initiated: boolean;
}
export interface HamiDirectSignal {
  from: string;
  to?: string;
  signal_id: string;
  kind: 'offer' | 'answer';
  sdp: string;
}
export interface HamiDirectPeerOptions {
  rtcConfiguration?: RTCConfiguration | (() => RTCConfiguration);
  relayOnly?: boolean;
  pcFactory?: (configuration: RTCConfiguration) => RTCPeerConnection;
  signalingTimeoutMs?: number;
  iceGatheringTimeoutMs?: number;
  onTrack?: (session: HamiDirectSession, track: MediaStreamTrack, streams: MediaStream[]) => void;
  onState?: (session: HamiDirectSession, state: HamiLiveStateValue) => void;
  onSnapshotRequest?: (session: HamiDirectSession, epoch: bigint, sequence: bigint) => void;
  onDataChannel?: (session: HamiDirectSession, channel: RTCDataChannel) => void;
  onConnectionState?: (session: HamiDirectSession, state: RTCPeerConnectionState) => void;
  onICEConnectionState?: (session: HamiDirectSession, state: RTCIceConnectionState) => void;
  onError?: (error: Error) => void;
  authorizeIncomingOffer?: (request: {
    peerID: string;
    signalID: string;
    kind: 'offer';
  }) => boolean | Promise<boolean>;
}
export declare class HamiDirectPeer {
  constructor(client: HamiClient, options?: HamiDirectPeerOptions);
  readonly sessions: Map<string, HamiDirectSession>;
  waitForSignalingReady(timeoutMs?: number): Promise<void>;
  offer(targetIdentity: string, stream: MediaStream): Promise<HamiDirectSession>;
  handleSignal(signal: HamiDirectSignal): Promise<HamiDirectSession | null>;
  sendState(signalID: string, frame: HamiLiveStateFrame): void;
  close(signalID: string): boolean;
  closeAll(): void;
}

export default HamiClient;
