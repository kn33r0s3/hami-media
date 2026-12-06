export type Role = 'publish' | 'subscribe';

export interface ClientConfig {
  baseURL: string;
  adminKey?: string;
  hmacKey?: string | Uint8Array;
  turnURL?: string;
  turnRESTSecret?: string;
  timeoutMs?: number;
  fetchImpl?: typeof fetch;
}

export interface RequestOptions {
  signal?: AbortSignal;
}

export interface Room {
  room: string;
  participants: number;
}

export interface Stats {
  active_rooms: number;
  publishers: number;
  subscribers: number;
  tracks: number;
  subscriptions: number;
  rtp_ingress_packets?: number;
  rtp_forwarded_packets?: number;
  rtp_queue_drops?: number;
  process_cpu_seconds?: number;
  process_heap_alloc_bytes?: number;
  process_goroutines?: number;
  rooms?: Array<Record<string, unknown>>;
}

export class HamiAPIError extends Error {
  readonly status: number;
  readonly apiMessage: string;
}

export class HamiRequestError extends Error {}

export interface HamiClient {
  issueToken(room: string, subject: string, role: Role, ttlSeconds?: number): string;
  createRoom(name: string, codec: string, options?: RequestOptions): Promise<Room>;
  listRooms(options?: RequestOptions): Promise<string[]>;
  deleteRoom(name: string, options?: RequestOptions): Promise<void>;
  revokeToken(token: string, options?: RequestOptions): Promise<void>;
  health(options?: RequestOptions): Promise<{ status: 'ready' }>;
  stats(options?: RequestOptions): Promise<Stats>;
}

export function createClient(config: ClientConfig): HamiClient;
