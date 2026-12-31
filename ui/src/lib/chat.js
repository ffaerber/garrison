// What the chats need besides Svelte: an agent's Markdown as safe HTML,
// and the stream of a turn read from a fetch. Plain functions, tested
// without a browser (test/).

// escapeHTML makes text safe inside HTML, also inside an attribute.
export function escapeHTML(s) {
  return s.replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' })[c]);
}

// A web address in escaped text, without the punctuation that ends a
// sentence after it, nor an escaped quote or bracket.
const notEntity = String.raw`(?!&(?:quot|#39|lt|gt);)`;
const url = String.raw`https?:\/\/(?:${notEntity}[^\s<>()"'])*${notEntity}[^\s<>()"'.,;:!?]`;

// inline is a line's text as HTML: `code`, **bold**, *italic* or _italic_,
// [links](https://...), pictures ![alt](https://...) and bare addresses.
// Everything is escaped first; only http(s) addresses become links.
function inline(s) {
  return s.split(/(`[^`\n]+`)/).map((part, i) => {
    if (i % 2) return `<code>${escapeHTML(part.slice(1, -1))}</code>`;
    let h = escapeHTML(part);
    const tags = [];
    const keep = (html) => `\u0000${tags.push(html) - 1}\u0000`;
    h = h.replace(new RegExp(String.raw`!\[([^\]\n]*)\]\((${url})\)`, 'g'), (_, alt, u) => keep(/\.webm$/.test(u)
      ? `<video src="${u}" aria-label="${alt}" controls muted playsinline preload="metadata"></video>` : `<img src="${u}" alt="${alt}">`));
    h = h.replace(new RegExp(String.raw`\[([^\]\n]+)\]\((${url})\)`, 'g'), (_, t, u) => keep(`<a href="${u}">${t}</a>`));
    h = h.replace(new RegExp(String.raw`(^|[\s(])(${url})`, 'g'), (_, p, u) => p + keep(`<a href="${u}">${u}</a>`));
    h = h.replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>');
    h = h.replace(/(^|[^*\w])\*([^*\s][^*\n]*)\*(?!\w)/g, '$1<em>$2</em>');
    h = h.replace(/(^|[^_\w])_([^_\s][^_\n]*?)_(?![\w_])/g, '$1<em>$2</em>');
    return h.replace(/\u0000(\d+)\u0000/g, (_, n) => tags[+n]);
  }).join('');
}

// markdown is an agent's answer as HTML: paragraphs, headings, lists,
// fenced code, tables and the inline forms above. Nothing it is given
// passes as HTML.
export function markdown(text) {
  const lines = (text || '').replace(/\r\n/g, '\n').split('\n');
  const out = [];
  let para = [];
  const flush = () => {
    if (para.length) out.push(`<p>${para.map(inline).join('<br>')}</p>`);
    para = [];
  };
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    let m;
    if ((m = line.match(/^\s*```/))) {
      flush();
      const code = [];
      for (i++; i < lines.length && !/^\s*```/.test(lines[i]); i++) code.push(lines[i]);
      out.push(`<pre><code>${escapeHTML(code.join('\n'))}</code></pre>`);
    } else if ((m = line.match(/^(#{1,6})\s+(.*)$/))) {
      flush();
      const n = Math.min(6, m[1].length + 2); // inside a message: h3 and smaller
      out.push(`<h${n}>${inline(m[2])}</h${n}>`);
    } else if (/^\s*([-*]|\d+[.)])\s+/.test(line)) {
      flush();
      const ordered = /^\s*\d/.test(line);
      const items = [];
      for (; i < lines.length && /^\s*([-*]|\d+[.)])\s+/.test(lines[i]); i++) {
        items.push(`<li>${inline(lines[i].replace(/^\s*([-*]|\d+[.)])\s+/, ''))}</li>`);
      }
      i--;
      const tag = ordered ? 'ol' : 'ul';
      out.push(`<${tag}>${items.join('')}</${tag}>`);
    } else if (/^\s*\|.*\|\s*$/.test(line) && /^\s*\|[\s:|-]+\|\s*$/.test(lines[i + 1] || '')) {
      flush();
      const cells = (l) => l.trim().replace(/^\||\|$/g, '').split('|').map((c) => inline(c.trim()));
      const head = cells(line);
      const rows = [];
      for (i += 2; i < lines.length && /^\s*\|.*\|\s*$/.test(lines[i]); i++) rows.push(cells(lines[i]));
      i--;
      out.push(`<table><thead><tr>${head.map((c) => `<th>${c}</th>`).join('')}</tr></thead><tbody>${rows.map((r) => `<tr>${r.map((c) => `<td>${c}</td>`).join('')}</tr>`).join('')}</tbody></table>`);
    } else if (line.trim() === '') {
      flush();
    } else {
      para.push(line);
    }
  }
  flush();
  return out.join('\n');
}

// sseReader reads Server-Sent Events from pieces of text as they come,
// calling onEvent(kind, data) with each event's data as JSON. Comments
// (keep-alives) are skipped.
export function sseReader(onEvent) {
  let buf = '';
  return (piece) => {
    buf += piece.replace(/\r\n/g, '\n');
    let i;
    while ((i = buf.indexOf('\n\n')) >= 0) {
      const block = buf.slice(0, i);
      buf = buf.slice(i + 2);
      let kind = 'message';
      const data = [];
      for (const line of block.split('\n')) {
        if (line.startsWith('event: ')) kind = line.slice(7);
        else if (line.startsWith('data: ')) data.push(line.slice(6));
      }
      if (!data.length) continue;
      let value;
      try { value = JSON.parse(data.join('\n')); } catch { continue; }
      onEvent(kind, value);
    }
  };
}

// turnState follows a turn as its events come: the steps it took, and its
// answer so far; done once it ended, with error if it failed.
export function turnState() {
  return { steps: '', text: '', next: [], done: false, error: '' };
}

// applyTurn is the state after one event of a turn.
export function applyTurn(s, kind, data) {
  switch (kind) {
    case 'step': return { ...s, steps: s.steps + (data.text || '') };
    case 'text': return { ...s, text: s.text + (data.text || '') };
    case 'retract': return { ...s, text: '' };
    case 'done': return { ...s, text: data.text ?? s.text, steps: data.steps ?? s.steps, next: data.next || [], done: true };
    case 'failed': return { ...s, done: true, error: data.error || 'the turn failed' };
  }
  return s;
}

// quiet says when someone stopped talking: once they spoke (a level above
// speak), a stretch of pause milliseconds below it. levels are [ms, level].
export function quiet(levels, { speak = 0.04, pause = 1500 } = {}) {
  let spoke = false, since = null;
  for (const [t, level] of levels) {
    if (level >= speak) { spoke = true; since = null; }
    else if (spoke && since === null) since = t;
  }
  return spoke && since !== null && levels.length > 0 && levels[levels.length - 1][0] - since >= pause;
}

// one returns fn run one call at a time: a call while one runs is dropped
// (false). A message sent twice before its chat exists, by two Enters,
// would otherwise make two chats and two turns.
export function one(fn) {
  let running = false;
  return async (...args) => {
    if (running) return false;
    running = true;
    try {
      await fn(...args);
      return true;
    } finally {
      running = false;
    }
  };
}

// whoDecides says, for an empty chat with an agent of unit, what becomes
// of what it changes there: decide is the unit's setting ('people',
// 'agents'), '' when it is not known or the agent works across units (the
// commander's). Never a promise of a review the unit does not make.
export function whoDecides(unit, decide) {
  const always = 'Members, secrets, opening an app to the public, restores and moves of data always wait for a person.';
  if (decide === 'people') return `In ${unit}, the human in the loop is on: what the agent changes waits for a person's approval.`;
  if (decide === 'agents') return `In ${unit}, the human in the loop is off: the agents merge and deploy ordinary changes by themselves. ${always}`;
  return 'What it changes goes to the unit it belongs to, and that unit says whether a person approves it first.';
}

// news tells whether the chat as read again holds a message the page does
// not show: its last one is another.
export function news(shown, read) {
  return read.length > 0 && read[read.length - 1].id !== shown[shown.length - 1]?.id;
}
