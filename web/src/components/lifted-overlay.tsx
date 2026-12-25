import { type ReactNode, type RefObject, useEffect, useRef } from "react";
import { CARD_FLAT_SHADOW, CARD_LIFT_SCALE, CARD_LIFT_SHADOW, nextLean } from "@/lib/drag-motion";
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
  cancel: () => void;
}

let activeGlide: ActiveGlide | null = null;

/** Cancels any running drop glide and immediately reveals its destination element. */
export function cancelActiveGlide() {
  if (!activeGlide) return;
  const current = activeGlide;
  activeGlide = null;
  current.cancel();
}

export interface GlideSpec {
  snapshot: OverlaySnapshot;
  /** Locates the destination DOM node after optimistic updates commit. */
  findTarget: () => HTMLElement | null;
  /** Optional rect to glide toward when the target is offscreen or collapsed. */
  fallbackRect?: DOMRect | null;
  /** "exact" glides cleanly to matching shapes; "fade" tapers into differently shaped targets. */
  morph?: "exact" | "fade";
  /** Set false when the caller hides the destination node via state to avoid a 1-frame flash. */
  hideTarget?: boolean;
  onSettled?: () => void;
}

/**
 * Glides a snapshot of the released drag overlay to its destination (or back on cancel),
 * straightening its tilt and flattening its shadow with the shared motion tokens.
 */
export function glideDroppedCard({
  snapshot,
  findTarget,
  fallbackRect,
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
  const startTransform = `translate(0px, 0px) rotate(${snapshot.tilt.toFixed(2)}deg) scale(${startScale})`;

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
    zIndex: "999",
    pointerEvents: "none",
    animation: "none",
    rotate: "0deg",
    scale: "1",
    transformOrigin: "center",
    transform: startTransform,
    boxShadow: liftShadow,
  });
  document.body.append(clone);

  let frame = 0;
  let animation: Animation | null = null;
  let hiddenTarget: HTMLElement | null = null;
  let previousVisibility = "";
  let done = false;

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
    onSettled?.();
  };

  const handle: ActiveGlide = { cancel: finish };
  activeGlide = handle;

  // Wait one frame so optimistic updates commit the target into its new slot before measuring.
  frame = requestAnimationFrame(() => {
    if (done) return;
    const target = findTarget();
    let endTransform = "translate(0px, 0px) rotate(0deg) scale(1)";
    let fade = false;

    if (target) {
      const dest = target.getBoundingClientRect();
      const dx = dest.left - startRect.left;
      const dy = dest.top - startRect.top;
      if (hideTarget) {
        hiddenTarget = target;
        previousVisibility = target.style.visibility;
        target.style.visibility = "hidden";
      }
      if (morph === "fade") {
        endTransform = `translate(${dx}px, ${dy}px) rotate(0deg) scale(0.96)`;
        fade = true;
      } else {
        endTransform = `translate(${dx}px, ${dy}px) rotate(0deg) scale(1)`;
      }
    } else if (fallbackRect) {
      const dx = fallbackRect.left - startRect.left;
      const dy = fallbackRect.top - startRect.top;
      endTransform = `translate(${dx}px, ${dy}px) rotate(0deg) scale(0.96)`;
      fade = true;
    } else {
      fade = true;
    }

    const keyframes: Keyframe[] = fade
      ? [
          { transform: startTransform, opacity: 1, boxShadow: liftShadow },
          { transform: endTransform, opacity: 0, boxShadow: CARD_FLAT_SHADOW },
        ]
      : [
          { transform: startTransform, boxShadow: liftShadow },
          { transform: endTransform, boxShadow: CARD_FLAT_SHADOW },
        ];

    animation = clone.animate(keyframes, { duration, easing: ease, fill: "forwards" });
    animation.onfinish = finish;
    animation.oncancel = finish;
  });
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
