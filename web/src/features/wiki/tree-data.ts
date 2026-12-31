import type { PageNode } from "@/api/types";
import { persisted } from "@/lib/persisted";

export interface TreeNode {
  page: PageNode;
  children: TreeNode[];
}

/** Keeps the order of the list. A page whose parent is not in it is shown at the top level. */
export function buildTree(pages: PageNode[]): TreeNode[] {
  const nodes = new Map(pages.map((page) => [page.id, { page, children: [] as TreeNode[] }]));
  const roots: TreeNode[] = [];
  for (const node of nodes.values()) {
    const parent = node.page.parent_id ? nodes.get(node.page.parent_id) : undefined;
    (parent ? parent.children : roots).push(node);
  }
  return roots;
}

/** The pages above one page, the nearest first. */
export function ancestors(pages: PageNode[], id: string | undefined): PageNode[] {
  const byId = new Map(pages.map((page) => [page.id, page]));
  const result: PageNode[] = [];
  let current = id ? byId.get(id) : undefined;
  while (current?.parent_id) {
    current = byId.get(current.parent_id);
    if (!current || result.includes(current)) break;
    result.push(current);
  }
  return result;
}

/** A page and all pages below it. */
export function branchOf(pages: PageNode[], id: string): PageNode[] {
  const below = new Map<string | null, PageNode[]>();
  for (const page of pages) {
    const beside = below.get(page.parent_id);
    if (beside) beside.push(page);
    else below.set(page.parent_id, [page]);
  }
  const branch = pages.filter((page) => page.id === id);
  // It grows while it is walked, level by level.
  for (const page of branch) branch.push(...(below.get(page.id) ?? []));
  return branch;
}

/** What visitors can get of a public page: only what is published. */
export const isPublished = (page: PageNode) =>
  page.state === "published" && page.archived_at === null;

/** Where a page lies: whether its wiki is public as a whole, and the page above it. */
export interface Place {
  wikiPublic: boolean;
  parent: PageNode | undefined;
}

/**
 * Whether moving a page makes it, or something published below it, readable without sign-in. A page
 * moved below a public one needs no switch of its own, so whoever moves it is asked or told first.
 */
export function becomesPublic(pages: PageNode[], id: string, from: Place, to: Place): boolean {
  const covers = ({ wikiPublic, parent }: Place) => wikiPublic || parent?.public_below === true;
  return (
    covers(to) &&
    !covers(from) &&
    branchOf(pages, id).some((page) => isPublished(page) && !page.is_public)
  );
}

/** A page cannot be moved to itself or below itself. */
export function isWithin(pages: PageNode[], id: string, rootId: string): boolean {
  return id === rootId || ancestors(pages, id).some((page) => page.id === rootId);
}

export function flatten(nodes: TreeNode[], depth = 0): { page: PageNode; depth: number }[] {
  return nodes.flatMap((node) => [
    { page: node.page, depth },
    ...flatten(node.children, depth + 1),
  ]);
}

/** Which pages were opened or closed by hand. The pages above the open one start open. */
export const expandedPages = persisted<Record<string, boolean>>("wiki.expanded", {});
