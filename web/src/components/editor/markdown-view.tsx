import { useQuery } from "@tanstack/react-query";
import { Check, Copy, ImageIcon } from "lucide-react";
import {
  type CSSProperties,
  createContext,
  createElement,
  Fragment,
  type MouseEvent,
  type ReactNode,
  use,
  useEffect,
  useMemo,
  useState,
} from "react";
import { toast } from "sonner";
import { workspacesQuery } from "@/api/workspaces";
import { IconButton } from "@/components/icon-button";
import { openIssue } from "@/features/issues";
import { t } from "@/i18n";
import { copyText } from "@/lib/clipboard";
import type { HighlightNode } from "./code-highlight";
import { chipAttributes, chipColor, type IssueRefs, useIssueRefs } from "./issue-refs";
import { parseMarkdown } from "./markdown/blocks";
import type { Block, Inline, Item } from "./markdown/syntax";
import {
  findIssueKeys,
  isOwnPath,
  isSafeHref,
  isScreenPath,
  splitWidth,
  userLink,
} from "./references";
import { isPlainClick, useFollow } from "./use-follow";
import "./content.css";

interface Surroundings {
  issues: IssueRefs;
  /** The slug of the workspace, for the address of an issue. */
  slug: string | undefined;
}

const SurroundingsContext = createContext<Surroundings>({ issues: new Map(), slug: undefined });

/** Children by position, which is what they are here. */
const inOrder = (nodes: ReactNode[]) => createElement(Fragment, null, ...nodes);

/** Rendered Markdown, without the editor. HTML in the text is shown as text. */
export function Markdown({ value, workspaceId }: { value: string; workspaceId?: string }) {
  const blocks = useMemo(() => parseMarkdown(value).map(({ block }) => block), [value]);
  const found = useMemo(() => [...new Set(keysInBlocks(blocks))], [blocks]);
  const issues = useIssueRefs(workspaceId, found);
  const { data: workspaces } = useQuery({
    ...workspacesQuery,
    enabled: Boolean(workspaceId) && issues.size > 0,
  });
  const slug = workspaces?.find((workspace) => workspace.id === workspaceId)?.slug;
  const surroundings = useMemo(() => ({ issues, slug }), [issues, slug]);
  return (
    <SurroundingsContext value={surroundings}>
      <div className="rich-text">{renderBlocks(blocks)}</div>
    </SurroundingsContext>
  );
}

function keysInBlocks(blocks: Block[]): string[] {
  return blocks.flatMap((block): string[] => {
    switch (block.type) {
      case "paragraph":
      case "heading":
        return keysInline(block.children);
      case "quote":
        return keysInBlocks(block.children);
      case "list":
        return block.items.flatMap((item) => keysInBlocks(item.children));
      case "table":
        return block.rows.flat().flatMap(keysInline);
      default:
        return [];
    }
  });
}

/** Keys in links and code are not turned into chips. */
function keysInline(nodes: Inline[]): string[] {
  return nodes.flatMap((node): string[] => {
    if (node.type === "text") return findIssueKeys(node.text).map(({ key }) => key);
    return "children" in node && node.type !== "link" ? keysInline(node.children) : [];
  });
}

function renderBlocks(blocks: Block[]): ReactNode {
  return inOrder(blocks.map(renderBlock));
}

function renderBlock(block: Block): ReactNode {
  switch (block.type) {
    case "paragraph":
      return <p>{renderInline(block.children)}</p>;
    case "heading":
      // The screen already has its h1.
      return createElement(
        `h${Math.min(block.level + 1, 6)}`,
        { "data-level": block.level },
        renderInline(block.children),
      );
    case "quote":
      return <blockquote>{renderBlocks(block.children)}</blockquote>;
    case "rule":
      return <hr />;
    case "code":
      return <CodeBlock language={block.language} text={block.text} />;
    case "raw": {
      if (block.kind === "definition") return null;
      const text = block.text.replace(/<!--[\s\S]*?-->|<br\s*\/?>/gi, "").trim();
      return text ? <pre className="raw-html">{text}</pre> : null;
    }
    case "list": {
      const tasks = block.items.some((item) => item.checked !== null);
      const items = inOrder(block.items.map(tasks ? renderTask : renderItem));
      const type = tasks ? "taskList" : undefined;
      if (!block.ordered) return <ul data-type={type}>{items}</ul>;
      return (
        <ol data-type={type} start={block.start === 1 ? undefined : block.start}>
          {items}
        </ol>
      );
    }
    case "table": {
      const [header = [], ...rows] = block.rows;
      const cells = (row: Inline[][], tag: "th" | "td") =>
        inOrder(
          row.map((cell, i) =>
            createElement(
              tag,
              { style: { textAlign: block.align[i] ?? undefined } },
              <p>{renderInline(cell)}</p>,
            ),
          ),
        );
      return (
        <div className="tableWrapper">
          <table>
            <thead>
              <tr>{cells(header, "th")}</tr>
            </thead>
            <tbody>{inOrder(rows.map((row) => createElement("tr", null, cells(row, "td"))))}</tbody>
          </table>
        </div>
      );
    }
  }
}

function renderItem(item: Item): ReactNode {
  return <li>{renderBlocks(item.children)}</li>;
}

function renderTask({ checked, children }: Item): ReactNode {
  return (
    <li data-type="taskItem" data-checked={String(checked)}>
      <label>
        <input
          type="checkbox"
          checked={checked === true}
          disabled
          aria-label={t(checked ? "editor.taskDone" : "editor.taskOpen")}
        />
      </label>
      <div>{renderBlocks(children)}</div>
    </li>
  );
}

function renderInline(nodes: Inline[], inLink = false): ReactNode {
  return inOrder(nodes.map((node) => renderNode(node, inLink)));
}

function renderNode(node: Inline, inLink: boolean): ReactNode {
  switch (node.type) {
    case "text":
      return inLink ? node.text : <TextWithKeys text={node.text} />;
    case "code":
      return <code>{node.text}</code>;
    case "html":
      return node.text.startsWith("<!--") ? null : <span className="raw-html">{node.text}</span>;
    case "break":
      return <br />;
    case "strong":
      return <strong>{renderInline(node.children, inLink)}</strong>;
    case "em":
      return <em>{renderInline(node.children, inLink)}</em>;
    case "strike":
      return <s>{renderInline(node.children, inLink)}</s>;
    case "underline":
      return <u>{renderInline(node.children, inLink)}</u>;
    case "link": {
      const user = userLink(node);
      return (
        <SafeLink href={node.href} title={node.title} className={user ? "mention" : undefined}>
          {renderInline(node.children, true)}
        </SafeLink>
      );
    }
    case "image": {
      const { alt, title } = node;
      const { src, width } = splitWidth(node.src);
      if (!isOwnPath(src)) {
        // Pictures from other sites are not loaded, so reading a text tells nobody about it.
        const text = (
          <span className="external-image">
            <ImageIcon aria-hidden="true" />
            {alt || src}
          </span>
        );
        if (inLink) return text;
        return (
          <SafeLink href={src} title={title}>
            {text}
          </SafeLink>
        );
      }
      const image = (
        <img
          src={src}
          alt={alt}
          title={title ?? undefined}
          width={width ?? undefined}
          loading="lazy"
        />
      );
      return inLink ? image : <SafeLink href={src}>{image}</SafeLink>;
    }
  }
}

interface SafeLinkProps {
  href: string;
  title?: string | null;
  className?: string;
  children: ReactNode;
}

function SafeLink({ href, title, className, children }: SafeLinkProps) {
  const follow = useFollow();
  if (!isSafeHref(href)) return <span title={href}>{children}</span>;
  if (isScreenPath(href)) {
    const onClick = (event: MouseEvent) => {
      if (!isPlainClick(event)) return;
      event.preventDefault();
      follow(href);
    };
    return (
      <a href={href} title={title ?? undefined} className={className} onClick={onClick}>
        {children}
      </a>
    );
  }
  return (
    <a href={href} title={title ?? undefined} target="_blank" rel="noopener noreferrer">
      {children}
    </a>
  );
}

function TextWithKeys({ text }: { text: string }) {
  const { issues, slug } = use(SurroundingsContext);
  const parts: ReactNode[] = [];
  let end = 0;
  for (const { key, from, to } of issues.size > 0 ? findIssueKeys(text) : []) {
    const issue = issues.get(key);
    if (!issue) continue;
    parts.push(
      text.slice(end, from),
      <a
        {...chipAttributes(issue)}
        className="issue-chip"
        style={{ "--status": chipColor(issue) } as CSSProperties}
        href={slug ? `/w/${slug}/issue/${key}` : undefined}
        onClick={(event) => {
          if (!isPlainClick(event)) return;
          event.preventDefault();
          openIssue(key);
        }}
      >
        {key}
      </a>,
    );
    end = to;
  }
  parts.push(text.slice(end));
  return inOrder(parts);
}

function CodeBlock({ language, text }: { language: string | null; text: string }) {
  const [colored, setColored] = useState<{ text: string; nodes: HighlightNode[] } | null>(null);
  const [copied, setCopied] = useState(false);

  useEffect(() => {
    if (!language) return;
    let current = true;
    import("./code-highlight").then(
      ({ highlightCode }) => {
        if (current) setColored({ text, nodes: highlightCode(language, text) });
      },
      () => {}, // The code stays readable without colors.
    );
    return () => {
      current = false;
    };
  }, [language, text]);

  useEffect(() => {
    if (!copied) return;
    const timer = setTimeout(() => setCopied(false), 1500);
    return () => clearTimeout(timer);
  }, [copied]);

  const copy = async () => {
    if (await copyText(text)) setCopied(true);
    else toast.error(t("editor.copyFailed"));
  };

  const nodes = language && colored?.text === text ? colored.nodes : [];
  return (
    <div className="code-block">
      <pre>
        <code>{nodes.length > 0 ? inOrder(nodes.map(renderColored)) : text}</code>
      </pre>
      <div className="code-tools">
        {language && <span>{language}</span>}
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
