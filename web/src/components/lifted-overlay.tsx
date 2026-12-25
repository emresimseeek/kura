import { type ReactNode, type RefObject, useEffect, useRef } from "react";
import {
  CARD_FLAT_SHADOW,
  CARD_LIFT_SCALE,
  CARD_LIFT_SHADOW,
  type GlideKind,
  MAX_GLIDE_WAIT_FRAMES,
  nextLean,
  resolveGlideTarget,
} from "@/lib/drag-motion";
import { motionDuration, motionEase, motionLiftShadow, prefersReducedMotion } from "@/lib/motion";
import { cn } from "@/lib/utils";

export interface OverlaySnapshot {
  node: HTMLElement;
  wrapper: HTMLElement | null;
  tilt: number;
  lifted: boolean;
}

export interface OverlayMotionHandle {
  read: () => OverlaySnapshot | null;
}

interface ActiveGlide {
  id?: string;
  cancel: () => void;
  redirect: (spec: {
    findTarget: () => HTMLElement | null;
    isInExpectedCell: (node: HTMLElement) => boolean;
    morph: "exact" | "fade";
    onSettled?: () => void;
  }) => void;
}

let activeGlide: ActiveGlide | null = null;

/** Cancels any running drop glide and immediately reveals its destination element. */
export function cancelActiveGlide() {
  if (!activeGlide) return;
  const current = activeGlide;
  activeGlide = null;
  current.cancel();
}

/**
 * Redirects an in-flight glide for `id` back toward its original cell from its live position.
 * Returns true if an active glide was found and redirected.
 */
export function revertActiveGlide(
  id: string,
  spec: {
    findTarget: () => HTMLElement | null;
    isInExpectedCell: (node: HTMLElement) => boolean;
    morph: "exact" | "fade";
    onSettled?: () => void;
  },
): boolean {
  if (!activeGlide || activeGlide.id !== id) return false;
  activeGlide.redirect(spec);
  return true;
}

export interface GlideSpec {
  id?: string;
  snapshot: OverlaySnapshot;
  kind: GlideKind;
  /** Exact rect of the soft field placeholder captured before ending the drag (no fade). */
  placeholderRect?: DOMRect | null;
  /** Locates the destination DOM node. Paired with `isInExpectedCell` to reject stale old nodes. */
  findTarget: () => HTMLElement | null;
  /** Returns true only when `node` stands in the cell/parent/day expected for this glide. */
  isInExpectedCell?: (node: HTMLElement) => boolean;
  /** "exact" glides cleanly to matching shapes; "fade" tapers into differently shaped targets. */
  morph?: "exact" | "fade";
  /** Set false when the caller hides the destination node via state to avoid a 1-frame flash. */
  hideTarget?: boolean;
  onSettled?: () => void;
}

/**
 * Glides a snapshot of the released drag overlay to its destination (or back on cancel/revert),
 * straightening its tilt and flattening its shadow with the shared motion tokens.
 */
export function glideDroppedCard({
  id,
  snapshot,
  kind,
  placeholderRect,
  findTarget,
  isInExpectedCell,
  morph = "exact",
  hideTarget = true,
  onSettled,
}: GlideSpec) {
  cancelActiveGlide();

  const duration = motionDuration("--motion-card-drop", 240);
  if (duration <= 0) {
    onSettled?.();
    return;
  }

  const ease = motionEase();
  const liftShadow = motionLiftShadow(CARD_LIFT_SHADOW);
  const startRect = (snapshot.wrapper ?? snapshot.node).getBoundingClientRect();
  if (startRect.width === 0 || startRect.height === 0) {
    onSettled?.();
    return;
  }

  const startScale = snapshot.lifted ? CARD_LIFT_SCALE : 1;
  let startTransform = `translate(0px, 0px) rotate(${snapshot.tilt.toFixed(2)}deg) scale(${startScale})`;
  let currentShadow = snapshot.lifted ? liftShadow : CARD_FLAT_SHADOW;

  const clone = snapshot.node.cloneNode(true) as HTMLElement;
  for (const element of clone.querySelectorAll("[id]")) element.removeAttribute("id");
  clone.setAttribute("aria-hidden", "true");
  clone.setAttribute("data-drag-glide", "");
  clone.inert = true;
  Object.assign(clone.style, {
    position: "fixed",
    left: `${startRect.left}px`,
    top: `${startRect.top}px`,
    width: `${startRect.width}px`,
    height: `${startRect.height}px`,
    margin: "0",
    zIndex: kind === "cancel" ? "45" : "999",
    pointerEvents: "none",
    visibility: "visible",
    animation: "none",
    rotate: "0deg",
    scale: "1",
    opacity: "1",
    transformOrigin: "center",
    transform: startTransform,
    boxShadow: currentShadow,
  });
  document.body.append(clone);

  let frame = 0;
  let animation: Animation | null = null;
  let hiddenTarget: HTMLElement | null = null;
  let previousVisibility = "";
  let done = false;
  let activeSettled = onSettled;

  const finish = () => {
    if (done) return;
    done = true;
    cancelAnimationFrame(frame);
    if (activeGlide === handle) activeGlide = null;
    if (hiddenTarget) {
      hiddenTarget.style.visibility = previousVisibility;
      hiddenTarget = null;
    }
    animation?.cancel();
    clone.remove();
    activeSettled?.();
  };

  const revealHidden = () => {
    if (!hiddenTarget) return;
    hiddenTarget.style.visibility = previousVisibility;
    hiddenTarget = null;
  };

  const runFadeInPlace = () => {
    if (done) return;
    animation = clone.animate(
      [
        { transform: startTransform, opacity: 1, boxShadow: currentShadow },
        { transform: startTransform, opacity: 0, boxShadow: CARD_FLAT_SHADOW },
      ],
      { duration, easing: ease, fill: "forwards" },
    );
    animation.onfinish = finish;
    animation.oncancel = finish;
  };

  const runAnimation = (
    dest: DOMRect,
    fade: boolean,
    waitAfterForTarget: () => HTMLElement | null,
    checkExpected: ((node: HTMLElement) => boolean) | undefined,
    waitAfter: boolean,
  ) => {
    if (done) return;
    const dx = dest.left - startRect.left;
    const dy = dest.top - startRect.top;
    const endTransform = fade
      ? `translate(${dx}px, ${dy}px) rotate(0deg) scale(0.96)`
      : `translate(${dx}px, ${dy}px) rotate(0deg) scale(1)`;
    const keyframes: Keyframe[] = fade
      ? [
          { transform: startTransform, opacity: 1, boxShadow: currentShadow },
          { transform: endTransform, opacity: 0, boxShadow: CARD_FLAT_SHADOW },
        ]
      : [
          { transform: startTransform, boxShadow: currentShadow },
          { transform: endTransform, boxShadow: CARD_FLAT_SHADOW },
        ];
    const anim = clone.animate(keyframes, { duration, easing: ease, fill: "forwards" });
    animation = anim;
    anim.oncancel = () => {
      if (animation === anim) finish();
    };
    anim.onfinish = () => {
      if (done || animation !== anim) return;
      if (!waitAfter) {
        finish();
        return;
      }
      // Keep the landed clone parked until the card stands in its new cell (bounded frames).
      let settledFrames = 0;
      const waitForCommit = () => {
        if (done || animation !== anim) return;
        const target = waitAfterForTarget();
        const ready = target ? (checkExpected ? checkExpected(target) : true) : false;
        if (ready || settledFrames >= MAX_GLIDE_WAIT_FRAMES) {
          finish();
          return;
        }
        settledFrames += 1;
        frame = requestAnimationFrame(waitForCommit);
      };
      waitForCommit();
    };
  };

  const startLoop = (params: {
    loopKind: GlideKind;
    loopPlaceholder: DOMRect | null | undefined;
    loopFindTarget: () => HTMLElement | null;
    loopCheckExpected?: (node: HTMLElement) => boolean;
    loopMorph: "exact" | "fade";
    loopHideTarget: boolean;
  }) => {
    let framesWaited = 0;
    const step = () => {
      if (done) return;
      const target = params.loopFindTarget();
      const inExpected = target
        ? params.loopCheckExpected
          ? params.loopCheckExpected(target)
          : true
        : false;
      const decision = resolveGlideTarget({
        kind: params.loopKind,
        hasPlaceholder: Boolean(params.loopPlaceholder),
        hasTargetNode: Boolean(target),
        targetInExpectedCell: inExpected,
        framesWaited,
      });
      if (decision.action === "wait") {
        framesWaited += 1;
        frame = requestAnimationFrame(step);
        return;
      }
      if (decision.action === "glide-placeholder" && params.loopPlaceholder) {
        runAnimation(
          params.loopPlaceholder,
          false,
          params.loopFindTarget,
          params.loopCheckExpected,
          true,
        );
        return;
      }
      if (decision.action === "glide-node" && target) {
        if (params.loopHideTarget) {
          hiddenTarget = target;
          previousVisibility = target.style.visibility;
          target.style.visibility = "hidden";
        }
        runAnimation(
          target.getBoundingClientRect(),
          params.loopMorph === "fade",
          params.loopFindTarget,
          params.loopCheckExpected,
          false,
        );
        return;
      }
      runFadeInPlace();
    };
    step();
  };

  const handle: ActiveGlide = {
    id,
    cancel: finish,
    redirect: ({
      findTarget: nextFind,
      isInExpectedCell: nextCheck,
      morph: nextMorph,
      onSettled: nextSettled,
    }) => {
      if (done) return;
      cancelAnimationFrame(frame);
      revealHidden();
      const computed = getComputedStyle(clone);
      startTransform =
        computed.transform && computed.transform !== "none" ? computed.transform : "none";
      currentShadow = computed.boxShadow || liftShadow;
      const oldAnimation = animation;
      animation = null;
      oldAnimation?.cancel();
      clone.style.transform = startTransform;
      clone.style.boxShadow = currentShadow;
      clone.style.opacity = "1";
      clone.style.zIndex = "45";
      activeSettled = nextSettled ?? activeSettled;
      startLoop({
        loopKind: "cancel",
        loopPlaceholder: null,
        loopFindTarget: nextFind,
        loopCheckExpected: nextCheck,
        loopMorph: nextMorph,
        loopHideTarget: false,
      });
    },
  };
  activeGlide = handle;

  // Placeholder glides start immediately without waiting for React to commit the new list.
  if (kind === "drop" && placeholderRect) {
    startLoop({
      loopKind: kind,
      loopPlaceholder: placeholderRect,
      loopFindTarget: findTarget,
      loopCheckExpected: isInExpectedCell,
      loopMorph: morph,
      loopHideTarget: hideTarget,
    });
    return;
  }

  frame = requestAnimationFrame(() =>
    startLoop({
      loopKind: kind,
      loopPlaceholder: placeholderRect,
      loopFindTarget: findTarget,
      loopCheckExpected: isInExpectedCell,
      loopMorph: morph,
      loopHideTarget: hideTarget,
    }),
  );
}

function pointerX(event: Event): number | null {
  if ("touches" in event) {
    const touch = (event as TouchEvent).touches[0];
    return touch ? touch.clientX : null;
  }
  return event instanceof MouseEvent ? event.clientX : null;
}

/**
 * Lifts a dragged overlay with scale 1.03, shadow, and smoothed pointer-direction lean up to 3.5°.
 * Keyboard drags and reduced-motion sessions keep a static shadow with no motion.
 */
export function LiftedOverlay({
  motionRef,
  keyboard = false,
  className,
  children,
}: {
  motionRef: RefObject<OverlayMotionHandle | null>;
  keyboard?: boolean;
  className?: string;
  children: ReactNode;
}) {
  const innerRef = useRef<HTMLDivElement>(null);
  const tiltRef = useRef(0);
  const liftedRef = useRef(false);

  useEffect(() => {
    const node = innerRef.current;
    if (!node) return;
    const animate = !keyboard && !prefersReducedMotion();
    liftedRef.current = animate;
    tiltRef.current = 0;

    motionRef.current = {
      read: () => ({
        node,
        wrapper: node.parentElement,
        tilt: tiltRef.current,
        lifted: liftedRef.current,
      }),
    };

    const liftShadow = motionLiftShadow(CARD_LIFT_SHADOW);

    if (!animate) {
      node.style.boxShadow = liftShadow;
      node.style.rotate = "";
      return () => {
        motionRef.current = null;
      };
    }

    const duration = motionDuration("--motion-card-move", 220);
    const ease = motionEase();
    const lift = node.animate(
      [
        { scale: 1, boxShadow: CARD_FLAT_SHADOW },
        { scale: CARD_LIFT_SCALE, boxShadow: liftShadow },
      ],
      { duration, easing: ease, fill: "forwards" },
    );

    let lastX: number | null = null;
    let pendingDx = 0;
    let appliedTilt = 0;
    let lastTime = performance.now();

    const onMove = (event: Event) => {
      const x = pointerX(event);
      if (x === null) return;
      if (lastX === null) {
        lastX = x;
        return;
      }
      pendingDx += x - lastX;
      lastX = x;
    };

    let frame = requestAnimationFrame(function step(now) {
      const next = nextLean(tiltRef.current, pendingDx, now - lastTime);
      pendingDx = 0;
      lastTime = now;
      tiltRef.current = next;
      if (Math.abs(next - appliedTilt) >= 0.02 || (next === 0 && appliedTilt !== 0)) {
        appliedTilt = next;
        node.style.rotate = next === 0 ? "" : `${next.toFixed(2)}deg`;
      }
      frame = requestAnimationFrame(step);
    });

    const listen = { capture: true, passive: true };
    window.addEventListener("mousemove", onMove, listen);
    window.addEventListener("touchmove", onMove, listen);
    return () => {
      cancelAnimationFrame(frame);
      window.removeEventListener("mousemove", onMove, listen);
      window.removeEventListener("touchmove", onMove, listen);
      lift.cancel();
      motionRef.current = null;
    };
  }, [keyboard, motionRef]);

  return (
    <div
      ref={innerRef}
      style={{ transformOrigin: "center" }}
      className={cn("relative cursor-grabbing", className)}
    >
      {children}
    </div>
  );
}
