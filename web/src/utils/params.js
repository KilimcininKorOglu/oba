/** Returns the parameters that have a value. */
export const filled = (params) => Object.fromEntries(Object.entries(params).filter(([, value]) => value));

/** Reads the start of the shown page from the URL. */
export const readOffset = (searchParams) => Math.max(0, parseInt(searchParams.get('offset'), 10) || 0);

/** Describes the shown page for the Pagination component. */
export const pageOf = (offset, limit, total = 0, hasMore = false) => ({ offset, limit, total, hasMore });
