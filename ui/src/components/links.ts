/** Makes a link in a line high enough for a finger, without moving what stands around it. */
export const finger = '-my-3 inline-block py-3 md:pointer-fine:my-0 md:pointer-fine:py-0';

/** The look of a link that stands alone, such as in a table. */
export const aloneLink = `${finger} text-primary hover:underline`;

/** The look of a link in a sentence, which its colour alone would not tell from the words around it. */
export const textLink = `${finger} text-primary underline`;
