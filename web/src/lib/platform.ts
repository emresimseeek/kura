export const isApple = /Mac|iPhone|iPad/.test(navigator.userAgent);

/** The name of the main modifier key on this computer. */
export const modKey = isApple ? "⌘" : "Ctrl";
