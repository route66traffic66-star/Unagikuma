// markdownHTML renders a small, escaped Markdown subset: the text of an
// announcement, in the console and on the public status pages. The first
// HTML of a public page comes from noticeHTML in
// internal/server/h_statushtml.go, which must give the same.
export function markdownHTML(src) {
  const esc = (s) => String(s).replace(/[&<>"]/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[c]));
  const inline = (s) => {
    const codes = [];
    let out = esc(s)
      .replace(/`([^`]+)`/g, (_, c) => { codes.push(`<code>${c}</code>`); return `\x00C${codes.length - 1}\x00`; })
      .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>')
      .replace(/\*([^*]+)\*/g, '<em>$1</em>')
      .replace(/\[([^\]]+)\]\((https?:[^)\s]+)\)/g, '<a href="$2" target="_blank" rel="noopener">$1</a>');
    for (let i = 0; i < codes.length; i++) out = out.replaceAll(`\x00C${i}\x00`, codes[i]);
    return out;
  };
  const lines = String(src || '').replace(/\r\n/g, '\n').split('\n');
  const out = [];
  let list = null;
  const flush = () => { if (list) { out.push(`<ul>${list}</ul>`); list = null; } };
  for (const line of lines) {
    const m = /^(#{1,3})\s+(.*)$/.exec(line);
    if (m) { flush(); out.push(`<h${m[1].length}>${inline(m[2])}</h${m[1].length}>`); continue; }
    if (/^>\s?/.test(line)) { flush(); out.push(`<blockquote>${inline(line.replace(/^>\s?/, ''))}</blockquote>`); continue; }
    if (/^[-*]\s+/.test(line)) { list = (list || '') + `<li>${inline(line.replace(/^[-*]\s+/, ''))}</li>`; continue; }
    if (!line.trim()) { flush(); continue; }
    flush();
    out.push(`<p>${inline(line)}</p>`);
  }
  flush();
  return out.join('') || `<p class="muted">${esc('')}</p>`;
}
