import { lazyRouteComponent } from "@tanstack/react-router";
import { Suspense } from "react";
import { t } from "@/i18n";
import { contentClass, frameClass } from "./frame";
import { Markdown } from "./markdown-view";
import type { EditorProps } from "./types";

export { Markdown } from "./markdown-view";
export type { EditorProps, EditorSelection } from "./types";

const RichEditor = lazyRouteComponent(() =>
  import("./rich/rich-editor").catch(() => import("./plain-editor")),
);

/** Asks for the code of the editor. Without effect once it is there. */
export const loadEditor = async () => RichEditor.preload?.();

/** The Markdown editor of issues, comments and pages. Its code loads when it is first shown. */
export function Editor(props: EditorProps) {
  const { value, workspaceId, readOnly, compact, placeholder, onHeadingLink } = props;
  const text = { value, workspaceId, onHeadingLink };
  if (readOnly) return <Markdown {...text} />;
  return (
    <Suspense
      fallback={
        <div aria-busy="true" className={frameClass(compact)}>
          <div className={contentClass(compact)}>
            {value ? (
              <Markdown {...text} />
            ) : (
              <p className="text-muted-foreground">{placeholder ?? t("common.loading")}</p>
            )}
          </div>
        </div>
      }
    >
      <RichEditor {...props} />
    </Suspense>
  );
}
