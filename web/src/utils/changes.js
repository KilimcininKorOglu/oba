/**
 * Returns the changes of an attribute that turn the values `before` into `after`.
 *
 * They name only the values that a person changed. So other values of the entry
 * stay, also those that somebody else added since the page loaded.
 */
export function valueChanges(attribute, before, after) {
  // A binary value is an object, so the values are compared as text.
  const missingIn = (values) => {
    const known = new Set(values.map((value) => JSON.stringify(value)));
    return (value) => !known.has(JSON.stringify(value));
  };
  const changes = [];
  const removed = before.filter(missingIn(after));
  const added = after.filter(missingIn(before));
  if (removed.length > 0) changes.push({ operation: 'delete', attribute, values: removed });
  if (added.length > 0) changes.push({ operation: 'add', attribute, values: added });
  return changes;
}

/** Returns the changes for a form that shows only the first value. An empty one removes it. */
export function firstValueChanges(attribute, values, first) {
  return valueChanges(attribute, values, [...(first ? [first] : []), ...values.slice(1)]);
}
