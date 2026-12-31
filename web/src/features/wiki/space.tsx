import { useNavigate } from "@tanstack/react-router";
import { createContext, use, useCallback } from "react";
import type { PageNode } from "@/api/types";

/** The wiki in the address. */
export interface WikiSpace {
  spaceId: string;
  workspaceId: string;
  slug: string;
  /** Left out for the wiki of the workspace. */
  projectId?: string;
  projectKey?: string;
  canWrite: boolean;
  canManage: boolean;
  /** Anyone can read the published pages without signing in. */
  isPublic?: boolean;
  /** Whether pages need the required sections of their template to be published. */
  standardsOn: boolean;
}

export const WikiContext = createContext<WikiSpace | null>(null);

export function useWiki(): WikiSpace {
  const space = use(WikiContext);
  if (!space) throw new Error("useWiki needs a wiki screen");
  return space;
}

/** A page in the trash can only be read, restored or removed. */
export function useCanEdit(page: Pick<PageNode, "deleted_at">) {
  return useWiki().canWrite && page.deleted_at === null;
}

/** Link props of a page in this wiki, or of its start without an ID. */
export function usePageLink() {
  const { slug, projectKey } = useWiki();
  return useCallback(
    (pageId?: string) =>
      projectKey
        ? ({
            to: "/w/$slug/p/$projectKey/wiki/{-$pageId}",
            params: { slug, projectKey, pageId },
          } as const)
        : ({ to: "/w/$slug/wiki/{-$pageId}", params: { slug, pageId } } as const),
    [slug, projectKey],
  );
}

export function useOpenPage() {
  const navigate = useNavigate();
  const link = usePageLink();
  return (pageId?: string) => void navigate(link(pageId));
}
