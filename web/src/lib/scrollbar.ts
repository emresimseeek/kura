/** The room that a box keeps free for its scroll bar, or 0 where it lies above the content. */
export function scrollbarWidth(): number {
  const probe = document.createElement("div");
  probe.style.cssText =
    "position: absolute; width: 5rem; overflow-y: auto; scrollbar-gutter: stable";
  document.body.append(probe);
  const width = probe.offsetWidth - probe.clientWidth;
  probe.remove();
  return width;
}
