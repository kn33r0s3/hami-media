// For the people who run the service: what is live, and what was reported.
import { api } from '../api.js';
import { ago, badge, button, count, face, h, put, sure, toast } from '../ui.js';

const DONE = { dismiss: 'No action', remove_message: 'Message deleted', end_broadcast: 'Broadcast ended', suspend_user: 'Account suspended' };

export function admin(app) {
  const element = h('div', { class: 'page admin' });
  let closed = false;
  let timer = null;

  async function load() {
    clearTimeout(timer);
    try {
      const [overview, open, resolved] = await Promise.all([api('GET', '/admin/overview'), api('GET', '/admin/reports'), api('GET', '/admin/reports?status=resolved')]);
      if (!closed) draw(overview, open.reports, resolved.reports);
    } catch (error) {
      if (!closed) put(element, h('div', { class: 'notice' }, h('h1', {}, 'Administration'), h('p', {}, error.message), button('Discover', () => app.go('/'), 'primary')));
      return;
    }
    if (!closed) timer = setTimeout(load, 20000);
  }

  function draw(overview, open, resolved) {
    const number = (value, label) => h('div', {}, h('dd', {}, String(value)), h('dt', {}, label));
    const verification = h('div');
    const inspect = button('Release verification', async () => {
      clearTimeout(timer);
      put(element, button('Back to administration', load, 'quiet'), verification);
      put(verification, h('p', { class: 'loading' }, 'Checking…'));
      try {
        const { checks } = await api('GET', '/admin/verification');
        if (closed) return;
        put(verification, h('h2', {}, 'Release verification'),
          h('p', { class: 'hint' }, 'Live checks cover only the stated operation. Other release gates require deployment-specific evidence.'),
          checks.map(check => h('article', { class: 'card-box' },
            h('h3', {}, check.title, ' ', badge(check.status, check.status === 'PASS' ? 'live' : 'warn')),
            h('p', { class: 'hint' }, 'Requirement: ', check.id, ' · Component: ', check.component),
            h('p', {}, check.explanation),
            h('p', { class: 'hint' }, 'Last verified: ', check.verifiedAt || 'Never', check.verifiedAt ? ' · Evidence: ' : ' · Evidence required: ', check.evidence),
            h('p', { class: 'hint' }, 'Environment: ', check.environment || 'No recorded environment'),
            check.reason && h('p', { class: 'hint' }, 'Reason: ', check.reason),
            h('p', { class: 'hint' }, 'Next: ', check.next))));
      } catch (error) {
        if (!closed) put(verification, h('p', { class: 'problem', role: 'alert' }, error.message));
      }
    }, 'quiet');
    put(element, h('h1', {}, 'Administration'),
      !overview.mediaReady && h('p', { class: 'problem', role: 'alert' }, 'The media server does not answer. Nobody can go live or watch.'),
      h('dl', { class: 'numbers' }, number(overview.broadcasts.length, 'live now'), number(overview.openReports, 'open reports'), number(overview.accounts, 'accounts'), number(overview.suspended, 'suspended')),
      inspect, verification,
      h('h2', {}, 'Reports'), open.length ? open.map(report) : h('p', { class: 'hint' }, 'No open reports.'),
      h('h2', {}, 'Live now'), overview.broadcasts.length ? h('div', { class: 'list' }, overview.broadcasts.map(broadcast)) : h('p', { class: 'hint' }, 'Nobody is live.'),
      resolved.length > 0 && h('details', {}, h('summary', {}, 'Closed reports'), resolved.map(closedReport)));
  }

  const act = (report, action, title, text, label) => async () => {
    if (title && !await sure(title, text, label)) return;
    await api('POST', '/admin/reports/' + report.id, { action });
    toast('Done.', 'good');
    await load();
  };

  function describe(report) {
    return [h('p', {}, badge(report.reason, 'warn'), ' ', h('strong', { dir: 'auto' }, report.target?.name || 'A deleted account'), report.target?.username && ' @' + report.target.username, ' in ', h('bdi', {}, report.roomTitle), ', ', ago(report.at), report.reporter && [' by ', h('bdi', {}, report.reporter)]),
      report.message && h('blockquote', { dir: 'auto' }, report.message), report.note && h('p', { class: 'hint', dir: 'auto' }, report.note)];
  }

  const report = entry => h('article', { class: 'card-box' }, describe(entry), h('div', { class: 'button-row' },
    button('No action', act(entry, 'dismiss'), 'quiet small'), entry.message && button('Delete message', act(entry, 'remove_message'), 'quiet small'),
    entry.roomId && button('End broadcast', act(entry, 'end_broadcast', 'End this broadcast?', 'It ends for everybody.', 'End broadcast'), 'danger small'),
    entry.target && !entry.target.suspended && button('Suspend account', act(entry, 'suspend_user', 'Suspend ' + entry.target.name + '?', 'This person is signed out everywhere and cannot sign in again.', 'Suspend'), 'danger small')));

  const closedReport = entry => h('article', { class: 'card-box' }, describe(entry), h('p', { class: 'hint' }, (DONE[entry.resolution] || entry.resolution) + ', ' + ago(entry.resolvedAt)),
    entry.target?.suspended && button('Lift the suspension', async () => { await api('DELETE', '/admin/users/' + entry.target.id + '/suspension'); toast('Done.', 'good'); await load(); }, 'quiet small'));

  const broadcast = room => h('div', { class: 'row' }, face(room.owner), h('span', { class: 'row-text' }, h('span', { class: 'card-title', dir: 'auto' }, room.title), h('span', { class: 'card-owner' }, h('bdi', {}, room.owner.name), ' · ', count(room.viewers, 'viewer', 'viewers'), room.visibility === 'private' && [' ', badge('Private')])),
    button('Open', () => app.go('/r/' + room.id), 'quiet small'),
    button('End', async () => { if (await sure('End this broadcast?', 'It ends for everybody.', 'End broadcast')) { await api('DELETE', '/rooms/' + room.id + '/broadcast'); await load(); } }, 'danger small'));

  put(element, h('p', { class: 'loading' }, 'Loading…'));
  load();
  return { title: 'Administration', element, close() { closed = true; clearTimeout(timer); } };
}
