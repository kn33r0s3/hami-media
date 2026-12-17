import HamiClient, {
  HamiClient as NamedHamiClient,
  HamiDirectPeer,
  type HamiClientOptions,
} from 'hami-media-client';

const options: HamiClientOptions = {
  serverUrl: 'http://localhost:8080',
  token: 'test-token',
  room: 'test-room',
  onTrack: (_track, _streams, mid, selectedTrack) => {
    const negotiatedMid: string | null = mid;
    const selectedPublisherID: string | undefined = selectedTrack?.publisherID;
    const selectedTrackID: string | undefined = selectedTrack?.trackID;
    void negotiatedMid;
    void selectedPublisherID;
    void selectedTrackID;
  },
};

const client = new HamiClient(options);
const namedClientConstructor: typeof HamiClient = NamedHamiClient;
const directPeer = new HamiDirectPeer(client);
const version: string = namedClientConstructor.VERSION;

void directPeer;
void version;
