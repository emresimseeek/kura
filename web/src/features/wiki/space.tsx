import { useNavigate } from "@tanstack/react-router";
import { createContext, use, useCallback } from "react";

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
  /** Whether pages need the required sections of their template to be published. */
  standardsOn: boolean;
}

export const WikiContext = createContext<WikiSpace | null>(null);

export function useWiki(): WikiSpace {
  const space = use(WikiContext);
  if (!space) throw new Error("useWiki needs a wiki screen");
  return space;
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
