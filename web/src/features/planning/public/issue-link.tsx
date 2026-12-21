import { Link, useSearch } from "@tanstack/react-router";
import type { ReactNode } from "react";

/** Opens an issue beside the board or list of a public project. */
export function PublicIssueLink({
  projectId,
  issueKey,
  className,
  children,
}: {
  projectId: string;
  issueKey: string;
  className?: string;
  children: ReactNode;
}) {
  const { view, issue } = useSearch({ from: "/public/$projectId" });
  return (
    <Link
      to="/public/$projectId"
      params={{ projectId }}
      search={{ view, issue: issueKey }}
      aria-current={issue === issueKey || undefined}
      className={className}
    >
      {children}
    </Link>
  );
}
