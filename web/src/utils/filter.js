/** Writes a value so that it can stand in a search filter (RFC 4515, section 3). */
export function escapeFilterValue(value) {
  return value.replace(/[\\*()\0]/g, (char) => `\\${char.charCodeAt(0).toString(16).padStart(2, '0')}`);
}

/** Returns the filter for entries of a class that have the text in one of the attributes. */
export function containsFilter(objectClass, attributes, text) {
  const ofClass = `(objectClass=${objectClass})`;
  const value = escapeFilterValue(text.trim());
  if (!value) return ofClass;
  return `(&${ofClass}(|${attributes.map(name => `(${name}=*${value}*)`).join('')}))`;
}

/** Returns the filter for entries that have one of the values. */
export function anyValueFilter(objectClass, attribute, values) {
  return `(&(objectClass=${objectClass})(|${values.map(value => `(${attribute}=${escapeFilterValue(value)})`).join('')}))`;
}

/** Returns the values of an attribute of an entry. */
export function attributeValues(entry, name) {
  return entry.attributes?.[name] ?? [];
}
