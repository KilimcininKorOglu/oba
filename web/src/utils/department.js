import { attributeValues } from './filter';

/** A group with this businessCategory is a department of the organization. */
export const departmentCategory = 'department';

export const departmentFilter = `(&(objectClass=groupOfNames)(businessCategory=${departmentCategory}))`;

/** Returns the values that mark the group as a department, in their stored spelling. */
export const departmentMarks = (group) =>
  attributeValues(group, 'businessCategory').filter(value => value.trim().toLowerCase() === departmentCategory);
