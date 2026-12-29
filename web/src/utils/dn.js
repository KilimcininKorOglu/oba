// Distinguished names as text (RFC 4514). The server decides which names are
// equal. These helpers only take names apart, build them and compare names that
// the server returned.

/** Splits at each separator that no backslash escapes. */
function split(text, separator) {
  const parts = [''];
  for (let i = 0; i < text.length; i++) {
    if (text[i] === separator) {
      parts.push('');
      continue;
    }
    parts[parts.length - 1] += text[i];
    if (text[i] === '\\' && i + 1 < text.length) {
      parts[parts.length - 1] += text[++i];
    }
  }
  return parts;
}

/** Removes the spaces around a value, but not an escaped space at its end. */
function trim(text) {
  const start = text.trimStart();
  const end = start.trimEnd();
  const escapes = end.match(/\\*$/)[0].length;
  return escapes % 2 === 1 && start.length > end.length ? `${end} ` : end;
}

function unescape(value) {
  const bytes = [];
  const encoder = new TextEncoder();
  for (const [, hex, escaped, plain] of value.matchAll(/\\([0-9a-fA-F]{2})|\\(.)|([^\\]+)/gsu)) {
    bytes.push(...(hex ? [parseInt(hex, 16)] : encoder.encode(escaped ?? plain)));
  }
  return new TextDecoder().decode(new Uint8Array(bytes));
}

/** Returns the names of all levels, the entry first. */
export function splitDN(dn) {
  return dn ? split(dn, ',') : [];
}

export function parentDN(dn) {
  return splitDN(dn).slice(1).join(',');
}

/** Returns the pairs of type and plain value of one level. */
function namingValues(rdn) {
  return split(rdn, '+').map((pair) => {
    const at = pair.indexOf('=');
    return [pair.slice(0, at).trim(), unescape(trim(pair.slice(at + 1)))];
  });
}

/** Returns the value that names the entry, as a person reads it. */
export function entryName(dn) {
  return dn ? namingValues(splitDN(dn)[0])[0][1] : '';
}

/** Tells if two texts name the same entry, apart from the case and the escapes. */
export function sameDN(a, b) {
  const form = (dn) => JSON.stringify(splitDN(dn).map((rdn) =>
    namingValues(rdn).map(([type, value]) => `${type}=${value}`.toLowerCase()).sort()));
  return form(a) === form(b);
}

/** Writes a value so that it can stand in a DN (RFC 4514, 2.4). */
export function escapeDNValue(value) {
  return value
    .replace(/[\\",;<>+]/g, '\\$&')
    .replaceAll('\0', '\\00')
    .replace(/ $/, '\\ ')
    .replace(/^[ #]/, '\\$&');
}
