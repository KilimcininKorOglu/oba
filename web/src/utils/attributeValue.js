// The API sends a text value as a string and any other one, such as a photo, as
// { base64: "..." }.
export const isBinary = (value) => typeof value === 'object' && value !== null;

// Every JPEG file starts with the bytes FF D8 FF.
export const isJPEG = (value) => value.base64.startsWith('/9j/');

export function binarySize(value) {
  const padding = value.base64.match(/=*$/)[0].length;
  const bytes = (value.base64.length / 4) * 3 - padding;
  return bytes < 1024 ? `${bytes} bytes` : `${(bytes / 1024).toFixed(1)} KB`;
}
