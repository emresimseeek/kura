import { cva, type VariantProps } from "class-variance-authority";
import { cn } from "cn";
import { Slot } from "radix-ui";
import {
  Children,
  type ComponentProps,
  Fragment,
  isValidElement,
  type ReactNode,
  useLayoutEffect,
  useRef,
} from "react";
import { SpinnerIcon } from "@/components/ui/spinner";

/** Inside the button, where it covers no neighbour and no container cuts it off. */
const innerRing =
  "focus-visible:border-ring focus-visible:ring-1 focus-visible:ring-ring focus-visible:ring-inset dark:focus-visible:border-ring";

/** Tactile press feedback; left off text links and rows/neighbours that should stay still. */
const pressClass = "motion-safe:active:not-disabled:not-aria-disabled:scale-(--motion-press-scale)";

const buttonVariants = cva(
  "group/button relative inline-flex shrink-0 items-center justify-center rounded-lg border border-transparent bg-clip-padding text-sm font-medium whitespace-nowrap transition-[color,background-color,border-color,opacity,scale] duration-(--motion-press) ease-(--motion-ease) outline-none select-none disabled:pointer-events-none not-data-pending:disabled:opacity-50 aria-invalid:border-destructive aria-invalid:ring-3 aria-invalid:ring-destructive/20 dark:aria-invalid:border-destructive/50 dark:aria-invalid:ring-destructive/40 [&_svg]:pointer-events-none [&_svg]:shrink-0 [&_svg:not([class*='size-'])]:size-4",
  {
    variants: {
      variant: {
        default: [
          pressClass,
          // The fill may have any color, so the ring stands around it.
          "focus-visible:ring-2 focus-visible:ring-ring border-button-border bg-button bg-clip-border text-button-foreground hover:bg-[color-mix(in_srgb,var(--button)_90%,var(--button-shade))] active:bg-[color-mix(in_srgb,var(--button)_80%,var(--button-shade))]",
        ],
        outline: [
          innerRing,
          pressClass,
          "border-border bg-background hover:bg-muted hover:text-foreground active:bg-foreground/10 aria-expanded:bg-muted aria-expanded:text-foreground dark:border-input dark:bg-input/30 dark:hover:bg-input/50 dark:active:bg-input",
        ],
        secondary: [
          innerRing,
          pressClass,
          "bg-clip-border bg-secondary text-secondary-foreground hover:bg-[color-mix(in_oklch,var(--secondary),var(--foreground)_5%)] active:bg-[color-mix(in_oklch,var(--secondary),var(--foreground)_10%)] aria-expanded:bg-secondary aria-expanded:text-secondary-foreground",
        ],
        ghost: [
          innerRing,
          pressClass,
          "hover:bg-muted hover:text-foreground active:bg-foreground/10 data-[state=open]:bg-muted data-[state=open]:text-foreground dark:hover:bg-muted/50 dark:active:bg-muted",
        ],
        destructive: [
          innerRing,
          pressClass,
          "bg-clip-border bg-destructive/10 text-destructive hover:bg-destructive/15 active:bg-destructive/20 dark:bg-destructive/15 dark:hover:bg-destructive/20 dark:active:bg-destructive/25",
        ],
        link: [
          innerRing,
          "text-primary underline decoration-primary/50 underline-offset-4 hover:decoration-primary",
        ],
      },
      size: {
        default:
          "h-8 gap-1.5 px-2.5 has-data-[icon=inline-end]:pr-2 has-data-[icon=inline-start]:pl-2",
        xs: "h-6 gap-1 px-2 text-xs has-data-[icon=inline-end]:pr-1.5 has-data-[icon=inline-start]:pl-1.5 [&_svg:not([class*='size-'])]:size-3",
        sm: "h-7 gap-1 px-2.5 has-data-[icon=inline-end]:pr-1.5 has-data-[icon=inline-start]:pl-1.5 [&_svg:not([class*='size-'])]:size-3.5",
        lg: "h-9 gap-1.5 px-2.5 has-data-[icon=inline-end]:pr-2 has-data-[icon=inline-start]:pl-2",
        icon: "size-8",
        "icon-xs": "size-6",
        "icon-sm": "size-7",
        "icon-lg": "size-9",
      },
      /** The side where the button ends a line. Its icon or text then stands on the edge. */
      edge: {
        start: "pull-start",
        end: "pull-end",
      },
    },
    compoundVariants: [
      { variant: ["ghost", "link"], size: ["default", "sm", "lg"], class: "[--pull:11px]" },
      { variant: ["ghost", "link"], size: "xs", class: "[--pull:9px]" },
      { variant: "ghost", size: "icon", class: "[--pull:8px]" },
      { variant: "ghost", size: "icon-lg", class: "[--pull:10px]" },
      { variant: "ghost", size: "icon-sm", class: "[--pull:6px]" },
      {
        variant: "ghost",
        size: "icon-xs",
        class: "[--pull:4px] has-data-[slot=user-avatar]:[--pull:2px]",
      },
    ],
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  },
);

function assignRef<T>(ref: React.Ref<T> | undefined, value: T | null) {
  if (typeof ref === "function") ref(value);
  else if (ref) ref.current = value;
}

/** Wraps consecutive raw text nodes while pending so CSS opacity hides them without affecting the spinner color or flex spacing. */
function wrapPendingText(children: ReactNode): ReactNode {
  const flat: ReactNode[] = [];
  const collect = (node: ReactNode) => {
    Children.forEach(node, (child) => {
      if (isValidElement<{ children?: ReactNode }>(child) && child.type === Fragment) {
        collect(child.props.children);
      } else {
        flat.push(child);
      }
    });
  };
  collect(children);
  const out: ReactNode[] = [];
  let run: (string | number)[] = [];
  const flush = () => {
    if (run.length === 0) return;
    const text = run.join("");
    if (text.trim() !== "") {
      out.push(
        <span key={`pending-text-${out.length}`} data-slot="pending-text">
          {text}
        </span>,
      );
    } else {
      out.push(text);
    }
    run = [];
  };
  for (const child of flat) {
    if (typeof child === "string" || typeof child === "number") run.push(child);
    else {
      flush();
      out.push(child);
    }
  }
  flush();
  return out;
}

function Button({
  ref,
  className,
  variant = "default",
  size = "default",
  edge,
  asChild = false,
  pending = false,
  disabled,
  children,
  ...props
}: ComponentProps<"button"> &
  VariantProps<typeof buttonVariants> & {
    asChild?: boolean;
    /** Shows a spinner after a short delay and blocks clicks at once. Not for asChild. */
    pending?: boolean;
  }) {
  const localRef = useRef<HTMLButtonElement>(null);
  const showPending = pending && !asChild;
  const iconOnly = typeof size === "string" && size.startsWith("icon");
  const Comp = asChild ? Slot.Root : "button";

  // When a button with text has a direct icon, overlay the spinner at that icon's exact box.
  // Without one (or on icon-only buttons), CSS centers the spinner over the hidden content.
  useLayoutEffect(() => {
    const button = localRef.current;
    if (!showPending || iconOnly || !button) return;
    const icon = button.querySelector<SVGElement>(":scope > svg:not([data-slot='spinner'])");
    if (!icon) return;
    const buttonRect = button.getBoundingClientRect();
    const iconRect = icon.getBoundingClientRect();
    if (iconRect.width === 0 || iconRect.height === 0) return;
    // Account for an active press scale so the spinner lands cleanly once the press settles.
    const scaleX = button.offsetWidth > 0 ? buttonRect.width / button.offsetWidth : 1;
    const scaleY = button.offsetHeight > 0 ? buttonRect.height / button.offsetHeight : 1;
    const x = (iconRect.left + iconRect.width / 2 - buttonRect.left) / scaleX - button.clientLeft;
    const y = (iconRect.top + iconRect.height / 2 - buttonRect.top) / scaleY - button.clientTop;
    const iconSize = Math.max(iconRect.width / scaleX, iconRect.height / scaleY);
    button.dataset.pendingIcon = "";
    icon.dataset.pendingTarget = "";
    button.style.setProperty("--spinner-x", `${x}px`);
    button.style.setProperty("--spinner-y", `${y}px`);
    button.style.setProperty("--spinner-size", `${iconSize}px`);
    return () => {
      delete button.dataset.pendingIcon;
      delete icon.dataset.pendingTarget;
      button.style.removeProperty("--spinner-x");
      button.style.removeProperty("--spinner-y");
      button.style.removeProperty("--spinner-size");
    };
  }, [showPending, iconOnly]);

  return (
    <Comp
      ref={(node: HTMLButtonElement | null) => {
        localRef.current = node;
        assignRef(ref, node);
      }}
      data-slot="button"
      data-variant={variant}
      data-size={size}
      data-pending={showPending ? "" : undefined}
      aria-busy={showPending || undefined}
      className={cn(buttonVariants({ variant, size, edge, className }))}
      disabled={disabled || pending}
      {...props}
    >
      {showPending ? (
        <>
          <span
            data-slot="pending-mark"
            aria-hidden="true"
            className="pointer-events-none absolute inset-0 flex items-center justify-center"
          >
            <SpinnerIcon />
          </span>
          {wrapPendingText(children)}
        </>
      ) : (
        children
      )}
    </Comp>
  );
}

export { Button, buttonVariants };
