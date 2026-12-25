import { type RefObject, useLayoutEffect } from "react";
import { motionDuration, motionEase } from "@/lib/motion";

interface ActiveExit {
  clone: HTMLElement;
  animation: Animation;
}

let activeExit: ActiveExit | null = null;

/** Stops any exiting panel clone immediately (e.g. when reopening or swapping skeleton -> panel). */
export function cancelPanelExit() {
  if (!activeExit) return;
  const { clone, animation } = activeExit;
  activeExit = null;
  animation.cancel();
  clone.remove();
}

const scrollSelector = "[data-slot='scroll-area'], .overflow-y-auto, .overflow-auto";
const fieldSelector = "input, textarea, select";

function copyLiveState(source: HTMLElement, target: HTMLElement) {
  const sourceFields = source.querySelectorAll<
    HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement
  >(fieldSelector);
  const targetFields = target.querySelectorAll<
    HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement
  >(fieldSelector);
  sourceFields.forEach((field, index) => {
    const copy = targetFields[index];
    if (!copy) return;
    copy.value = field.value;
    if (field instanceof HTMLInputElement && copy instanceof HTMLInputElement) {
      copy.checked = field.checked;
    }
  });
  for (const element of target.querySelectorAll("[id]")) {
    element.removeAttribute("id");
  }
}

function copyScrollOffsets(source: HTMLElement, target: HTMLElement) {
  const sourceBoxes = source.querySelectorAll<HTMLElement>(scrollSelector);
  const targetBoxes = target.querySelectorAll<HTMLElement>(scrollSelector);
  sourceBoxes.forEach((box, index) => {
    const copy = targetBoxes[index];
    if (!copy) return;
    if (box.scrollTop) copy.scrollTop = box.scrollTop;
    if (box.scrollLeft) copy.scrollLeft = box.scrollLeft;
  });
}

/**
 * Slides a detached snapshot of the issue panel off the right edge while the real element
 * unmounts right away, so focus returns and the screen underneath accepts input immediately.
 */
export function exitIssuePanel(node: HTMLElement) {
  const duration = motionDuration("--motion-panel-out", 220);
  if (duration <= 0 || !node.isConnected) return;

  cancelPanelExit();

  const rect = node.getBoundingClientRect();
  if (rect.width === 0 || rect.height === 0) return;

  const computed = getComputedStyle(node);
  const startX =
    computed.transform && computed.transform !== "none"
      ? new DOMMatrixReadOnly(computed.transform).m41
      : 0;
  const naturalLeft = rect.left - startX;
  const endX = Math.max(0, window.innerWidth - naturalLeft);

  const clone = node.cloneNode(true) as HTMLElement;
  copyLiveState(node, clone);
  clone.setAttribute("aria-hidden", "true");
  clone.setAttribute("data-panel-exit", "");
  clone.inert = true;
  // Drop .panel so layout checks do not treat the exiting overlay as an open panel.
  clone.classList.remove("panel", "panel-in", "min-[1420px]:static", "min-[1420px]:z-auto");
  clone.classList.remove("min-[1420px]:shadow-none");
  Object.assign(clone.style, {
    position: "fixed",
    left: `${naturalLeft}px`,
    top: `${rect.top}px`,
    right: "auto",
    bottom: "auto",
    width: `${rect.width}px`,
    height: `${rect.height}px`,
    margin: "0",
    zIndex: "40",
    pointerEvents: "none",
    animation: "none",
    transform: `translateX(${startX}px)`,
    backgroundColor: computed.backgroundColor,
    border: computed.border,
    borderRadius: computed.borderRadius,
    overflow: "clip",
    boxShadow:
      computed.boxShadow !== "none"
        ? computed.boxShadow
        : "0 10px 15px -3px rgb(0 0 0 / 0.1), 0 4px 6px -4px rgb(0 0 0 / 0.1)",
  });

  document.body.append(clone);
  copyScrollOffsets(node, clone);

  const animation = clone.animate(
    [{ transform: `translateX(${startX}px)` }, { transform: `translateX(${endX}px)` }],
    { duration, easing: motionEase(), fill: "forwards" },
  );
  const cleanup = () => {
    if (activeExit?.clone !== clone) return;
    activeExit = null;
    clone.remove();
  };
  activeExit = { clone, animation };
  animation.onfinish = cleanup;
  animation.oncancel = cleanup;
}

/** Coordinates entry cancellation and exit sliding for the issue panel route element. */
export function useIssuePanelMotion(ref: RefObject<HTMLElement | null>, enabled = true) {
  useLayoutEffect(() => {
    if (!enabled) return;
    cancelPanelExit();
    const element = ref.current;
    return () => {
      if (element) exitIssuePanel(element);
    };
  }, [ref, enabled]);
}
