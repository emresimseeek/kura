import { markedAccount } from "@/api/session";
import type { Show } from "@/components/editor/markdown-view";
import { t } from "@/i18n";

// The server answers a preview with the addresses of the public routes, which answer only while the
// switch is on. These lead the manager to what stands behind them in the meantime.

/** The words the server puts where a link led to something private. */
const placeholders = {
  "Sign in to view": "planning.public.releases.signIn",
  "Sign in to view issue": "planning.public.releases.signInIssue",
  "Sign in to view page": "planning.public.releases.signInPage",
  "Sign in to view file": "planning.public.releases.signInFile",
} as const;

const words: Show["words"] = (href, text) =>
  href === "/sign-in" && Object.hasOwn(placeholders, text)
    ? t(placeholders[text as keyof typeof placeholders])
    : undefined;

/** Where the path continues below a root, or undefined when it is not below it. */
function below(href: string, root: string): string | undefined {
  if (href === root) return "";
  return href.startsWith(`${root}/`) || href.startsWith(`${root}#`)
    ? href.slice(root.length)
    : undefined;
}

/** The sign-in that leads back to a path of this app. The sign-in refuses every other address. */
const signInTo = (back: string) => `/sign-in?redirect=${encodeURIComponent(back)}`;

/** How a text of the wiki is shown. Signing in from a page leads to that page itself. */
export function wikiShow(spaceId: string, pageId: string, preview: boolean): Show {
  const signIn = signInTo(`/p/${pageId}`);
  return {
    words,
    address: (href) => {
      if (href === "/sign-in") return signIn;
      if (!preview) return href;
      const file = below(href, `/api/v1/public/spaces/${spaceId}/files`);
      if (file) return `/api/v1/files${file}`;
      const page = below(href, `/public/spaces/${spaceId}`);
      return page === undefined ? href : `/preview/wiki/${spaceId}${page}`;
    },
  };
}

/**
 * How release notes are shown. Signing in from them leads back to the address the visitor was at,
 * `back`. A preview has no screen for one version, so it stays on the list.
 */
export function releaseShow(projectId: string, preview: boolean, back: string): Show {
  return {
    words,
    address: (href) => {
      // To who is signed in already it would lead to where they are.
      if (href === "/sign-in") return markedAccount() === null ? signInTo(back) : href;
      return preview && below(href, `/public/${projectId}/releases`) !== undefined
        ? `/preview/releases/${projectId}`
        : href;
    },
  };
}
