export type Layer = 'base' | 'middle' | 'top';
export type ClientState = 'idle' | 'watching' | 'live' | 'left';

export interface SubscriptionDetails {
  subscriptionID: string;
  publisherID: string;
  trackID: string;
}

export interface HamiClientOptions {
  serverUrl: string;
  token: string;
  room: string;
  publisherID?: string;
  viewerID?: string;
  subscriberID?: string;
  viewerLeavePath?: string;
  displayName?: string;
  simulcast?: boolean;
  pcFactory?: (configuration: RTCConfiguration) => RTCPeerConnection;
  fetchImpl?: typeof fetch;
  getUserMedia?: typeof navigator.mediaDevices.getUserMedia;
  onTrack?: (track: MediaStreamTrack, streams: MediaStream[], details?: SubscriptionDetails) => void;
  onConnectionState?: (state: RTCIceConnectionState, details?: SubscriptionDetails) => void;
  onError?: (error: Error & { code?: string }) => void;
  onMemberJoined?: (member: Member) => void;
  onMemberLeft?: (member: { id: string }) => void;
  onChat?: (message: ChatMessage) => void;
}

export interface Member {
  id: string;
  name?: string;
  room: string;
  joined_at: string;
  tracks: Array<{ id: string; kind: string }>;
}

export interface ChatMessage {
  from: string;
  text: string;
  at: string;
}

export interface SubscribeOptions {
  layer?: Layer;
  subscriptionID?: string;
  subscriberID?: string;
  switching?: boolean;
}

export interface SubscribeResult {
  room: string;
  layer: string;
  renditionDecision: unknown;
  subscriptionID: string;
}

export declare class HamiClient {
  constructor(options: HamiClientOptions);
  static VERSION: string;
  static LAYERS: readonly Layer[];
  serverUrl: string;
  token: string;
  room: string;
  publisherID: string;
  viewerID: string;
  subscriberID: string;
  pc: RTCPeerConnection | null;
  publishPC: RTCPeerConnection | null;
  subscribe(publisherID: string, trackID: string, options?: SubscribeOptions): Promise<SubscribeResult>;
  unsubscribe(subscriptionID?: string): Promise<boolean>;
  join(): Promise<SubscribeResult>;
  switchLayer(layer: Layer, subscriptionID?: string): Promise<{ layer: string; switchMs: number; subscriptionID: string }>;
  publish(stream: MediaStream): Promise<{ published: number; simulcast: boolean; renditions: string[] }>;
  stopPublishing(): Promise<void>;
  muteAudio(muted: boolean): void;
  muteVideo(muted: boolean): void;
  replaceVideoTrack(track: MediaStreamTrack): Promise<{ replaced: true }>;
  shareScreen(): Promise<{ sharing: true }>;
  stopScreenShare(): Promise<void>;
  connectEvents(room?: string): void;
  sendChat(text: string): Promise<unknown>;
  getMembers(room?: string): Promise<{ members: Member[] }>;
  getState(): ClientState;
  leave(): Promise<void>;
}

export default HamiClient;
export const LAYERS: readonly Layer[];
