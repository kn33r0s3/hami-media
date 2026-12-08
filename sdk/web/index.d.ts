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

export interface HamiClientOptions {
  serverUrl: string;
  token: string;
  room: string;
  publisherID?: string;
  viewerID?: string;
  subscriberID?: string;
  displayName?: string;
  simulcast?: boolean;
  iceGatheringTimeoutMs?: number;
  rtcConfiguration?: RTCConfiguration;
  pcFactory?: (configuration: RTCConfiguration) => RTCPeerConnection;
  fetchImpl?: typeof fetch;
  getUserMedia?: (constraints: MediaStreamConstraints) => Promise<MediaStream>;
  eventSourceFactory?: (url: string) => EventSource;
  viewerLeavePath?: string | false;
  onTrack?: (track: MediaStreamTrack, streams: MediaStream[]) => void;
  onConnectionState?: (state: RTCIceConnectionState) => void;
  onError?: (error: HamiError) => void;
  onMemberJoined?: (member: HamiMember) => void;
  onMemberLeft?: (member: { id: string }) => void;
  onChat?: (message: { from: string; text: string; at: string }) => void;
  onPeerSignal?: (signal: {
    from: string;
    signal_id: string;
    kind: 'offer' | 'answer';
    sdp: string;
  }) => void;
}

export interface HamiError extends Error {
  code: string;
}
export declare class HamiClient {
  static readonly VERSION: string;
  static readonly LAYERS: readonly HamiLayer[];
  static scrubDetail(detail: unknown): string;
  static readonly HamiError: (code: string, message: string) => HamiError;
  static setH264CodecPreference(transceiver: RTCRtpTransceiver): void;
  static simulcastEncodingParameters(): RTCRtpEncodingParameters[];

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
  switchLayer(layer: HamiLayer): Promise<{ layer: HamiLayer; switchMs: number }>;
  getState(): string;
  leave(): Promise<void>;
}
export default HamiClient;
