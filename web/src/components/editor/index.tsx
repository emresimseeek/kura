import { Suspense } from "react";
import { ErrorState } from "@/components/error-state";
import { PartBoundary } from "@/components/part-boundary";
import { t } from "@/i18n";
import { lazyPart } from "@/lib/lazy-part";
import { contentClass, frameClass } from "./frame";
import { Markdown } from "./markdown-view";
import type { EditorProps } from "./types";

export { Markdown } from "./markdown-view";
export type {
  EditorPictures,
  EditorProps,
  EditorSelection,
  LiveIssues,
  LiveIssuesProps,
} from "./types";

const RichEditor = lazyPart(() =>
  import("./rich/rich-editor").catch(() => import("./plain-editor")),
);

/** Asks for the code of the editor. Without effect once it is there. */
export const loadEditor = async () => RichEditor.preload?.();

/** The Markdown editor of issues, comments and pages. Its code loads when it is first shown. */
export function Editor(props: EditorProps) {
  const { value, workspaceId, readOnly, compact, placeholder, onHeadingLink, liveIssues } = props;
  const text = { value, workspaceId, onHeadingLink, liveIssues };
  if (readOnly) return <Markdown {...text} />;
  return (
    <PartBoundary
      failed={(error, retry) => (
        <div className={frameClass(compact)}>
          {value && (
            <div className={contentClass(compact)}>
              <Markdown {...text} />
            </div>
          )}
          <ErrorState error={error} onRetry={retry} className="px-3 py-3" />
        </div>
      )}
    >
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
    </PartBoundary>
  );
}
