const longestSide = 400; // Pixels. The photo is part of the entry, so it stays small.

/**
 * Reads an image file and returns it as a value of jpegPhoto. The new picture has
 * only the pixels, so it has no place or date of the camera.
 */
export async function readPhoto(file) {
  let image;
  try {
    image = await createImageBitmap(file);
  } catch {
    throw new Error(`${file.name} is not an image that this browser can read`);
  }
  const scale = Math.min(1, longestSide / Math.max(image.width, image.height));
  const canvas = document.createElement('canvas');
  canvas.width = Math.max(1, Math.round(image.width * scale));
  canvas.height = Math.max(1, Math.round(image.height * scale));
  const context = canvas.getContext('2d');
  context.fillStyle = '#ffffff'; // JPEG has no transparent pixels.
  context.fillRect(0, 0, canvas.width, canvas.height);
  context.drawImage(image, 0, 0, canvas.width, canvas.height);
  image.close();
  return { base64: canvas.toDataURL('image/jpeg', 0.85).split(',')[1] };
}
