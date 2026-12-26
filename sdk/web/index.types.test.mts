// Checked with `--module nodenext`, which resolves the package as Node.js does.
import HamiClient, {
  HamiClient as NamedHamiClient,
  HamiDirectPeer,
  type HamiClientOptions,
} from 'hami-media-client';

const options: HamiClientOptions = {
  serverUrl: 'http://localhost:8080',
  token: 'test-token',
  room: 'test-room',
};
const client: NamedHamiClient = new HamiClient(options);
const sameConstructor: typeof HamiClient = NamedHamiClient;

void new HamiDirectPeer(client);
void sameConstructor;
