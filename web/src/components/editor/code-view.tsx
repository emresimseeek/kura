import { Check, Code, Copy, Workflow } from "lucide-react";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { toast } from "sonner";
import { IconButton } from "@/components/icon-button";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import type { HighlightNode, highlightCode } from "./code-highlight";
import { DiagramPicture, DiagramProblem, isDiagram, useDiagram } from "./diagram";
import { inOrder } from "./in-order";

interface CodeProps {
  language: string | null;
  text: string;
}

/** A block of code while reading. A diagram is drawn. */
export function CodeBlock({ language, text }: CodeProps) {
  return isDiagram(language) ? (
    <DiagramBlock text={text} />
  ) : (
    <ColoredCode language={language} text={text} />
  );
}

function ColoredCode({ language, text }: CodeProps) {
  const [colored, setColored] = useState<
    ({ text: string } & ReturnType<typeof highlightCode>) | null
  >(null);

  useEffect(() => {
    let current = true;
    import("./code-highlight").then(
      ({ highlightCode }) => {
        if (current) setColored({ text, ...highlightCode(language, text) });
      },
      () => {}, // The code stays readable without colors.
    );
    return () => {
      current = false;
    };
  }, [language, text]);

  const shown = colored?.text === text ? colored : null;
  return (
    <CodeFrame text={text} label={language ?? shown?.language}>
      <pre>
        <code>{shown?.nodes.length ? inOrder(shown.nodes.map(renderColored)) : text}</code>
      </pre>
    </CodeFrame>
  );
}

function DiagramBlock({ text }: { text: string }) {
  const place = useRef<HTMLDivElement>(null);
  const diagram = useDiagram(text, place);
  const [asCode, setAsCode] = useState(false);
  const current = diagram?.text === text ? diagram : null;
  const drawing = current && !current.problem ? current.drawing : null;
  const showsDrawing = drawing !== null && !asCode;
  return (
    <div ref={place}>
      <CodeFrame
        text={text}
        label={showsDrawing ? null : "mermaid"}
        tools={
          drawing && (
            <IconButton
              size="icon-xs"
              label={t(asCode ? "editor.showDiagram" : "editor.showCode")}
              onClick={() => setAsCode(!asCode)}
            >
              {asCode ? <Workflow aria-hidden="true" /> : <Code aria-hidden="true" />}
            </IconButton>
          )
        }
      >
        {showsDrawing ? (
          <DiagramPicture drawing={drawing} />
        ) : (
          <pre>
            <code>{text}</code>
          </pre>
        )}
      </CodeFrame>
      {current?.problem && <DiagramProblem problem={current.problem} />}
    </div>
  );
}

interface CodeFrameProps {
  /** What the copy button copies. */
  text: string;
  label: string | null | undefined;
  tools?: ReactNode;
  children: ReactNode;
}

function CodeFrame({ text, label, tools, children }: CodeFrameProps) {
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);

  const copy = async () => {
    if (await copyText(text)) setCopied(true);
    else toast.error(t("editor.copyFailed"));
  };

  return (
    <div className="code-block">
      {children}
      <div className="code-tools">
        {label && <span>{label}</span>}
        {tools}
        <IconButton
          size="icon-xs"
          label={t(copied ? "editor.copied" : "editor.copyCode")}
          onClick={() => void copy()}
        >
          {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
        </IconButton>
      </div>
    </div>
  );
}

function renderColored(node: HighlightNode): ReactNode {
  if (node.type === "text") return node.value;
  if (node.type !== "element") return null;
  const { className } = node.properties;
  return (
    <span className={Array.isArray(className) ? className.join(" ") : undefined}>
      {inOrder(node.children.map(renderColored))}
    </span>
  );
}
