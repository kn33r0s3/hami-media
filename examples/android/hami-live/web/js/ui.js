// Page elements. Everything that people wrote goes through text nodes.

const PATHS = {
  back: 'M15 5l-7 7 7 7', close: 'M6 6l12 12M18 6L6 18', check: 'M5 12.5l4.5 4.5L19 7.5', more: 'M12 5.5v.01M12 12v.01M12 18.5v.01',
  home: 'M4 11l8-7 8 7v8a1 1 0 0 1-1 1h-4v-6H9v6H5a1 1 0 0 1-1-1z', person: 'M12 12a4 4 0 1 0 0-8 4 4 0 0 0 0 8zM4.5 20a7.5 7.5 0 0 1 15 0',
  people: 'M9 11.5a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7zM2.5 19.5a6.5 6.5 0 0 1 13 0M16 4.8a3.5 3.5 0 0 1 0 6.4M18 14.2a6.5 6.5 0 0 1 3.5 5.3',
  search: 'M11 18a7 7 0 1 0 0-14 7 7 0 0 0 0 14zM16 16l4.5 4.5', send: 'M4 12l16-7-6 15-3-6.5z', live: 'M12 14a2 2 0 1 0 0-4 2 2 0 0 0 0 4zM7.8 16.2a6 6 0 0 1 0-8.4M16.2 7.8a6 6 0 0 1 0 8.4M4.9 19.1a10 10 0 0 1 0-14.2M19.1 4.9a10 10 0 0 1 0 14.2',
  sound: 'M4 9.5v5h3.5L12 18.5v-13L7.5 9.5zM15.5 9a4 4 0 0 1 0 6M18 6.5a7.8 7.8 0 0 1 0 11', silent: 'M4 9.5v5h3.5L12 18.5v-13L7.5 9.5zM16 9.5l5 5M21 9.5l-5 5',
  mic: 'M12 14.5a3 3 0 0 0 3-3v-5a3 3 0 0 0-6 0v5a3 3 0 0 0 3 3zM6 11.5a6 6 0 0 0 12 0M12 17.5V21', micoff: 'M9 9v2.5a3 3 0 0 0 4.6 2.5M15 11V6.500a3 3 0 0 0-5.700-1.300M6 11.500a6 6 0 0 0 9.500 4.900M18 11.500a6 6 0 0 1-.5 2.400M12 17.500V21M4 4l16 16',
  camera: 'M4 7.500h10a1 1 0 0 1 1 1v7a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-7a1 1 0 0 1 1-1zM15 11l6-3.500v9L15 13', cameraoff: 'M8 7.500h6a1 1 0 0 1 1 1v5M15 11l6-3.500v9L15.500 13.300M14 16.500H4a1 1 0 0 1-1-1v-7a1 1 0 0 1 1-1M4 4l16 16',
  flip: 'M4 12a8 8 0 0 1 13.700-5.600L20 8.500M20 4v4.500h-4.500M20 12a8 8 0 0 1-13.700 5.600L4 15.500M4 20v-4.500h4.500', share: 'M12 15V4M8 7.500L12 3.500l4 4M5 12v7a1 1 0 0 0 1 1h12a1 1 0 0 0 1-1v-7',
  flag: 'M6 21V4M6 4.500h11l-2 4 2 4H6', bin: 'M5 7h14M10 7V4.500h4V7M7 7l1 13h8l1-13', chat: 'M4 5h16v11H9l-5 4z', gauge: 'M4.500 17a8.500 8.500 0 1 1 15 0M12 14l4-5', lock: 'M6 11h12v9H6zM8.500 11V8a3.500 3.500 0 0 1 7 0v3',
  hand: 'M8 12V6a1.500 1.500 0 0 1 3 0v5M11 11V4.500a1.500 1.500 0 0 1 3 0V11M14 11V6a1.500 1.500 0 0 1 3 0v8a6 6 0 0 1-6 6c-3 0-4.500-1.500-6.500-5.500-.8-1.600 1.200-2.700 2.200-1.300L8 15', shield: 'M12 3.500l7 2.500v6c0 4.500-3 7.500-7 8.500-4-1-7-4-7-8.500V6z'
};

export function icon(name) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 24 24');
  svg.setAttribute('class', 'icon');
  svg.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS('http://www.w3.org/2000/svg', 'path');
  path.setAttribute('d', PATHS[name]);
  svg.append(path);
  return svg;
}

// h('button', { class: 'button', onclick }, 'Text', child, …)
export function h(tag, properties = {}, ...children) {
  const element = document.createElement(tag);
  for (const [name, value] of Object.entries(properties)) {
    if (value === undefined || value === null || value === false) continue;
    if (name.startsWith('on')) element.addEventListener(name.slice(2), value);
    else if (name === 'class') element.className = value;
    else if (name in element && !name.startsWith('aria')) element[name] = value;
    else element.setAttribute(name, value === true ? '' : value);
  }
  element.append(...children.flat(3).filter(child => child !== undefined && child !== null && child !== false && child !== ''));
  return element;
}

export function put(parent, ...children) {
  parent.replaceChildren(...children.flat(3).filter(child => child !== undefined && child !== null && child !== false && child !== ''));
  return parent;
}

// A round button with an icon. Its label is read aloud and shown as a hint.
export function iconButton(name, label, onclick, extra = '') {
  return h('button', { type: 'button', class: 'round ' + extra, title: label, 'aria-label': label, onclick }, icon(name));
}

export function setIcon(button, name, label) {
  if (button.title === label) return;
  button.replaceChildren(icon(name));
  button.title = label;
  button.setAttribute('aria-label', label);
}

// While the work runs, the button cannot be pressed again.
export function action(button, work) {
  button.addEventListener('click', async () => {
    if (button.getAttribute('aria-busy') === 'true') return;
    button.setAttribute('aria-busy', 'true');
    try {
      await work();
    } catch (error) {
      toast(error.message || 'This did not work. Please try again.', 'bad');
    } finally {
      button.removeAttribute('aria-busy');
    }
  });
  return button;
}

export const button = (label, work, kind = '') => action(h('button', { type: 'button', class: 'button ' + kind }, label), work);

export function field(label, input, hint) {
  return h('label', { class: 'field' }, h('span', { class: 'field-label' }, label), input, hint && h('small', {}, hint));
}

export function choice(name, options, value, onchange) {
  return h('select', { name, value, onchange }, options.map(([id, label]) => h('option', { value: id, selected: id === value }, label)));
}

let toasts = null;
export function toast(message, kind = '') {
  toasts ??= document.body.appendChild(h('div', { class: 'toasts', role: 'status', 'aria-live': 'polite' }));
  if ([...toasts.children].some(child => child.textContent === message)) return;
  const note = h('div', { class: 'toast ' + kind }, message);
  toasts.append(note);
  setTimeout(() => note.remove(), Math.max(4000, message.length * 80));
}

// A dialog of the page. Resolves with the value of the button, or null.
export function ask({ title, text, content, buttons, onclose }) {
  return new Promise(resolve => {
    let busy = false; // a double tap does its work once
    const dialog = h('dialog', { class: 'dialog', 'aria-label': title },
      h('h2', {}, title), text && h('p', {}, text), content,
      h('div', { class: 'dialog-buttons' }, buttons.map(([label, value, kind]) => h('button', {
        type: 'button', class: 'button ' + (kind || ''),
        async onclick() {
          if (typeof value === 'function' && busy) return;
          busy = true;
          try {
            const result = typeof value === 'function' ? await value(dialog) : value;
            if (result !== undefined) { answer = result; dialog.close(); }
          } finally {
            busy = false;
          }
        }
      }, label))));
    let answer = null;
    dialog.addEventListener('close', () => { dialog.remove(); onclose?.(); resolve(answer); });
    // Enter in a field does what the last button does.
    dialog.addEventListener('keydown', event => {
      if (event.key === 'Enter' && !event.isComposing && event.target.matches('input:not([type="checkbox"])')) dialog.querySelector('.dialog-buttons').lastElementChild.click();
    });
    dialog.addEventListener('click', event => { if (event.target === dialog) dialog.close(); });
    document.body.append(dialog);
    dialog.showModal();
  });
}

export const sure = (title, text, yes, kind = 'danger') => ask({ title, text, buttons: [['Cancel', false, 'quiet'], [yes, true, kind]] });

// A list of things to do. entries: [[icon, label, work, kind], …]
export function menu(title, entries) {
  const list = h('div', { class: 'menu' }, entries.filter(Boolean).map(([symbol, label, work, kind]) => h('button', {
    type: 'button', class: 'menu-item ' + (kind || ''),
    async onclick(event) {
      event.currentTarget.closest('dialog').close();
      try { await work(); } catch (error) { toast(error.message, 'bad'); }
    }
  }, icon(symbol), label)));
  return ask({ title, content: list, buttons: [['Close', null, 'quiet']] });
}

export const initials = name => [...new Intl.Segmenter(undefined, { granularity: 'grapheme' }).segment(String(name || '?').trim())]
  .map(part => part.segment).filter((part, index, all) => index === 0 || all[index - 1] === ' ').slice(0, 2).join('').toUpperCase();

// The same person always gets the same colour.
export function face(person, extra = '') {
  let sum = 0;
  for (const letter of String(person.id || person.name)) sum = (sum * 31 + letter.codePointAt(0)) % 997;
  return h('span', { class: 'face tone-' + sum % 6 + ' ' + extra, 'aria-hidden': 'true' }, initials(person.name));
}

export const badge = (text, kind = '') => h('span', { class: 'badge ' + kind }, text);

export function count(number, one, many) {
  return number + ' ' + (number === 1 ? one : many);
}

export function ago(time, now = Date.now()) {
  const minutes = Math.max(0, Math.round((now - time) / 60000));
  if (minutes < 1) return 'just now';
  if (minutes < 60) return minutes + ' min ago';
  if (minutes < 48 * 60) return Math.round(minutes / 60) + ' h ago';
  return Math.round(minutes / 1440) + ' days ago';
}

export function clock(seconds) {
  const parts = [Math.floor(seconds / 3600), Math.floor(seconds / 60) % 60, Math.floor(seconds) % 60];
  return (parts[0] ? parts : parts.slice(1)).map((part, index) => index ? String(part).padStart(2, '0') : String(part)).join(':');
}
