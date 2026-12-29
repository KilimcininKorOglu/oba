import { entryName } from './dn';
import { attributeValues } from './filter';

// The attributes of a person that the form and the details show, apart from the
// name, the email and the groups. inetOrgPerson allows them (RFC 2798), and
// posixAccount allows those of a Linux account (RFC 2307).

export const contactFields = [
  { name: 'telephoneNumber', label: 'Phone', type: 'tel' },
  { name: 'mobile', label: 'Mobile', type: 'tel' }
];

export const workFields = [
  { name: 'title', label: 'Job title' },
  { name: 'employeeNumber', label: 'Employee number' },
  { name: 'employeeType', label: 'Employment type' }
];

export const addressFields = [
  { name: 'physicalDeliveryOfficeName', label: 'Office' },
  { name: 'street', label: 'Street' },
  { name: 'postalCode', label: 'Postal code' },
  { name: 'l', label: 'City' }
];

const number = { inputMode: 'numeric', pattern: '[0-9]+', title: 'Digits only' };

// An account has all required ones or none of these fields.
export const linuxFields = [
  { name: 'uidNumber', label: 'User number (UID)', required: true, ...number },
  { name: 'gidNumber', label: 'Group number (GID)', required: true, ...number },
  { name: 'homeDirectory', label: 'Home directory', required: true, placeholder: '/home/name' },
  { name: 'loginShell', label: 'Login shell', placeholder: '/bin/bash' },
  { name: 'gecos', label: 'Comment (gecos)' }
];

/** The attributes with one text each. The form keeps them under their names. */
export const textAttributes = [
  'givenName', 'sn', 'mail', 'manager', 'departmentNumber',
  ...[contactFields, workFields, addressFields, linuxFields].flat().map(({ name }) => name)
];

export const personName = (person) => attributeValues(person, 'cn')[0] || entryName(person.dn);

export const hasLinuxAccount = (form) => linuxFields.some(({ name }) => form[name]);
