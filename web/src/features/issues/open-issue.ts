type Opener = (key: string) => void;

let opener: Opener = () => {};

/** Opens an issue in the side panel over the current screen. Takes an ID or a key. */
export function openIssue(key: string) {
  opener(key);
}

/** The panel host answers openIssue for as long as it is on screen. */
export function serveOpenIssue(next: Opener): () => void {
  opener = next;
  return () => {
    if (opener === next) opener = () => {};
  };
}
