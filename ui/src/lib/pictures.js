// Pictures for a message in the chat: made smaller here, so a phone's photo
// of several megabytes is sent in a moment, and drawn anew, so what the
// phone wrote into it (where it was taken) never leaves the phone.

export const MOST = 6; // in one message
const SIDE = 1600; // the longer side, in pixels: enough to read a receipt

// fit is how large a picture w by h is sent: its longer side at most side.
export function fit(w, h, side = SIDE) {
  const k = Math.min(1, side / Math.max(w, h));
  return [Math.max(1, Math.round(w * k)), Math.max(1, Math.round(h * k))];
}

// shrink is the file as a JPEG in base64, upright as the phone meant it.
export async function shrink(file) {
  let bitmap;
  try {
    bitmap = await createImageBitmap(file, { imageOrientation: 'from-image' });
  } catch {
    throw new Error(`${file.name || 'The file'} is not a picture this browser can read.`);
  }
  const [w, h] = fit(bitmap.width, bitmap.height);
  const canvas = document.createElement('canvas');
  canvas.width = w;
  canvas.height = h;
  const g = canvas.getContext('2d');
  g.fillStyle = '#fff'; // a see-through part would turn black
  g.fillRect(0, 0, w, h);
  g.drawImage(bitmap, 0, 0, w, h);
  bitmap.close();
  return canvas.toDataURL('image/jpeg', 0.85).split(',')[1];
}

// picturesIn are the pictures among what was pasted or dropped.
export const picturesIn = (data) => [...(data?.files || [])].filter((f) => f.type.startsWith('image/'));
