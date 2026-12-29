type Opener = () => void;

const noop: Opener = () => {};

let opener = noop;

/** Opens the "Report to Kura" dialog when the workspace shell is on screen. */
export function openReportDialog() {
  opener();
}

/** The workspace shell answers openReportDialog for as long as it is on screen. */
export function serveOpenReportDialog(next: Opener): () => void {
  opener = next;
  return () => {
    if (opener === next) opener = noop;
  };
}
