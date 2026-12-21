type Opener = (key: string) => void;

/** Screens without the panel, such as the settings, keep what is typed there. */
const openTab: Opener = (key) => {
  window.open(`/i/${encodeURIComponent(key)}`, "_blank", "noopener");
};

let opener = openTab;

/** Opens an issue in the side panel over the current screen. Takes an ID or a key. */
export function openIssue(key: string) {
  opener(key);
}

/** The panel host answers openIssue for as long as it is on screen. */
export function serveOpenIssue(next: Opener): () => void {
  opener = next;
  return () => {
    if (opener === next) opener = openTab;
  };
}
