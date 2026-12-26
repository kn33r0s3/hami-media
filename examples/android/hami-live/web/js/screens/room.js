// What the watch screen and the studio share: links, reports, moderation.
import { api } from '../api.js';
import { share } from '../native.js';
import { ask, choice, field, h, menu, toast } from '../ui.js';

export async function shareRoom(room) {
  const address = location.origin + '/r/' + room.id + (room.visibility === 'private' && room.invite ? '#invite=' + room.invite : '');
  try {
    if (await share(room.title, address)) toast('Link copied.', 'good');
  } catch {
    const input = h('input', { type: 'text', readOnly: true, value: address, 'aria-label': 'Link', onfocus: () => input.select() });
    ask({ title: 'Share this link', content: input, buttons: [['Close', null, 'quiet']] });
  }
}

const REASONS = { spam: 'Spam or fraud', abuse: 'Insults or bullying', violence: 'Violence or threats', sexual: 'Sexual content', illegal: 'Something illegal', other: 'Something else' };

export async function report(app, room, { message, userId } = {}) {
  const reason = choice('reason', app.config.reportReasons.map(id => [id, REASONS[id] || id]), 'spam');
  const note = h('textarea', { rows: 3, maxLength: app.config.limits.note, placeholder: 'What happened? (optional)' });
  const sent = await ask({
    title: message ? 'Report this message' : 'Report this broadcast',
    text: 'The report goes to the people who run this service.',
    content: h('div', { class: 'form' }, field('Reason', reason), field('Note', note)),
    buttons: [['Cancel', null, 'quiet'], ['Send report', async () => {
      try {
        await api('POST', '/reports', { roomId: room.id, message: message?.seq, userId, reason: reason.value, note: note.value });
        return true;
      } catch (error) {
        toast(error.message, 'bad');
        return undefined; // the dialog stays open
      }
    }, 'primary']]
  });
  if (sent) toast('Thank you. Your report was sent.', 'good');
}

export async function removePerson(room, person) {
  const everything = h('input', { type: 'checkbox', checked: true });
  const answer = await ask({
    title: 'Remove ' + person.name + '?', text: 'This person can no longer watch or write in this room. You can undo this in the list of people.',
    content: h('label', { class: 'check' }, everything, 'Also delete the messages'),
    buttons: [['Cancel', null, 'quiet'], ['Remove', true, 'danger']]
  });
  if (!answer) return;
  await api('POST', '/rooms/' + room.id + '/removals', { userId: person.id, deleteMessages: everything.checked });
  toast(person.name + ' was removed.', 'good');
}

// Everything that this person may do with a chat message.
export function messageMenu(app, room, you, message, chat) {
  const own = message.user.id === app.user?.id;
  const moderate = you.canModerate && !own && message.user.id !== room.owner.id;
  menu(message.user.name, [
    ['chat', 'Copy the text', () => navigator.clipboard.writeText(message.text).then(() => toast('Copied.', 'good'), () => toast('Copying is not possible here.', 'bad'))],
    (own || you.canModerate) && ['bin', 'Delete the message', () => api('DELETE', '/rooms/' + room.id + '/messages/' + message.seq), 'danger'],
    moderate && ['shield', 'Remove ' + message.user.name + ' from the room', () => removePerson(room, message.user), 'danger'],
    !own && ['flag', 'Report the message', () => report(app, room, { message })],
    !own && !moderate && ['silent', 'Hide everything from ' + message.user.name, () => { chat.hide(message.user.id); toast('You do not see messages from ' + message.user.name + ' any more. Others still do.'); }]
  ]);
}
