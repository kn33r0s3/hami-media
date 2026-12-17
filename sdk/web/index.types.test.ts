import HamiClient, {
  HamiClient as NamedHamiClient,
  HamiDirectPeer,
  type HamiClientOptions,
} from 'hami-media-client';

const options: HamiClientOptions = {
  serverUrl: 'http://localhost:8080',
  token: 'test-token',
  room: 'test-room',
  onTrack: (_track, _streams, mid) => {
    const negotiatedMid: string | null = mid;
    void negotiatedMid;
  },
};

const client = new HamiClient(options);
const namedClientConstructor: typeof HamiClient = NamedHamiClient;
const directPeer = new HamiDirectPeer(client);
const version: string = namedClientConstructor.VERSION;

void directPeer;
void version;
