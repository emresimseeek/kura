import {
  type CSSProperties,
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { WidthEdge } from "@/components/width-edge";
import { t } from "@/i18n";
import { treeColumnClass } from "./measures";
import { treeLimits, treeStore, treeWidth, widestTree } from "./tree-width";

interface TreeColumnProps {
  withPage: boolean;
  /** Only a picture of it while the wiki loads, which cannot be dragged. */
  picture?: boolean;
  children: ReactNode;
}

/** The list of pages, as wide as chosen. Beside a page on a wide screen, alone on a phone. */
export function TreeColumn({ withPage, picture, children }: TreeColumnProps) {
  const column = useRef<HTMLDivElement>(null);
  const chosen = treeStore.use();
  return (
    <div
      ref={column}
      className={`${treeColumnClass(withPage)} print:hidden`}
      style={{ "--tree": treeWidth(chosen) } as CSSProperties}
    >
      {children}
      {!picture && <TreeEdge column={column} />}
    </div>
  );
}

/** While it is dragged only the style of the column changes, and nothing beside this edge is drawn anew. */
function TreeEdge({ column }: { column: RefObject<HTMLDivElement | null> }) {
  const [{ width, max }, setSize] = useState({ width: treeLimits.min, max: treeLimits.max });

  const measure = useCallback(() => {
    const element = column.current;
    const both = element?.parentElement;
    if (both) setSize({ width: element.offsetWidth, max: widestTree(both.clientWidth) });
  }, [column]);

  // Not a layout effect: the column around this edge is only known after those.
  useEffect(() => {
    const element = column.current;
    if (!element?.parentElement) return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    observer.observe(element.parentElement);
    return () => observer.disconnect();
  }, [column, measure]);

  const draw = (chosen: number | null) => {
    column.current?.style.setProperty("--tree", treeWidth(chosen));
    // At once, because the next key goes on from here.
    measure();
  };

  return (
    <WidthEdge
      label={t("wiki.tree.width")}
      width={width}
      min={treeLimits.min}
      max={max}
      onDrag={draw}
      onChange={(chosen) => {
        draw(chosen);
        treeStore.set(chosen);
      }}
      onReset={() => {
        draw(null);
        treeStore.remove();
      }}
      left="100%"
      // More room to take it on the side of the page, where nothing else is up to its gutter.
      className="z-20 before:absolute before:inset-y-0 before:-right-2 before:left-0 max-lg:hidden pointer-coarse:before:-right-4"
    />
  );
}
