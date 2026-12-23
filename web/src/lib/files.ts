/** The picture types that the server shows in the browser and an editor shows in the text. */
export const pictureTypes = /^image\/(?:png|jpeg|gif|webp|avif)$/;

const fileAddress = /\/api\/v1\/files\/([A-Za-z0-9-]+)/g;

/**
 * The files that a text does not show or link to. Pictures, links and the width chosen for a
 * picture all name it as /api/v1/files/ID, with the width behind a #.
 */
export function filesOutsideText<T extends { id: string }>(files: readonly T[], text: string): T[] {
  const inText = new Set([...text.matchAll(fileAddress)].map((match) => match[1]));
  return files.filter((file) => !inText.has(file.id));
}
