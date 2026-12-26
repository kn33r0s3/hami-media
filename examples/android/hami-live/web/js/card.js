// The picture that viewers see while a host's camera is off.
import { h, initials } from './ui.js';

export function makeCard(name, text = 'Camera is off', upright = true) {
  const [width, height] = upright ? [360, 640] : [640, 360];
  const canvas = h('canvas', { width, height });
  const context = canvas.getContext('2d');
  const middle = [width / 2, height / 2];
  let tick = 0;
  function draw() {
    const shade = context.createLinearGradient(0, 0, width, height);
    shade.addColorStop(0, '#22386b');
    shade.addColorStop(1, '#0c1425');
    context.fillStyle = shade;
    context.fillRect(0, 0, width, height);
    context.fillStyle = '#8aa4ff';
    context.beginPath();
    context.arc(middle[0], middle[1] - 40, 70, 0, 2 * Math.PI);
    context.fill();
    context.textAlign = 'center';
    context.textBaseline = 'middle';
    context.fillStyle = '#0a1226';
    context.font = '700 54px system-ui, sans-serif';
    context.fillText(initials(name), middle[0], middle[1] - 38);
    context.fillStyle = '#f3f6ff';
    context.font = '600 24px system-ui, sans-serif';
    context.fillText(name, middle[0], middle[1] + 65, width - 40);
    // Something must move, or somebody who joins later gets no picture.
    context.fillStyle = tick++ % 2 ? '#a9b6d0' : '#9fadc9';
    context.font = '400 18px system-ui, sans-serif';
    context.fillText(text, middle[0], middle[1] + 100, width - 40);
  }
  draw();
  const track = canvas.captureStream(4).getVideoTracks()[0];
  const timer = setInterval(draw, 400);
  return {
    track,
    stop() {
      clearInterval(timer);
      track.stop();
    }
  };
}
