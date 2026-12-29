import { isBinary, isJPEG } from '../utils/attributeValue';

function initials(name) {
  const words = name.trim().split(/\s+/);
  const letters = words.length > 1 ? [words[0], words.at(-1)] : [words[0]];
  return letters.map(word => [...word][0] ?? '').join('').toLocaleUpperCase();
}

/** Shows a value of jpegPhoto, or the initials of the name without one. */
export default function PersonPhoto({ photo, name, className = 'size-11' }) {
  if (photo && isBinary(photo) && isJPEG(photo)) {
    return <img src={`data:image/jpeg;base64,${photo.base64}`} alt="" className={`${className} shrink-0 rounded-lg object-cover`} />;
  }
  return (
    <span aria-hidden="true" className={`${className} grid shrink-0 place-items-center rounded-lg bg-section-tint font-semibold`}>
      {initials(name)}
    </span>
  );
}
