import { cn } from "@/lib/utils";
import antigravityLogo from "./program-logos/antigravity.svg";
import geminiLogo from "./program-logos/gemini-cli.svg";
import codeLogo from "./program-logos/vs-code.svg";

export interface AgentProgram {
  id: string;
  label: string;
}

/**
 * The known programs of agents in the order shown when creating one.
 * Covers every distinct label of KnownPrograms in internal/service/programs.go.
 */
export const agentPrograms: readonly AgentProgram[] = [
  { id: "claude code", label: "Claude Code" },
  { id: "codex", label: "Codex" },
  { id: "antigravity", label: "Antigravity" },
  { id: "gemini cli", label: "Gemini CLI" },
  { id: "opencode", label: "OpenCode" },
  { id: "cursor", label: "Cursor" },
  { id: "vs code", label: "VS Code" },
  { id: "cline", label: "Cline" },
  { id: "roo code", label: "Roo Code" },
  { id: "zed", label: "Zed" },
];

export function findAgentProgram(id: string | null | undefined): AgentProgram | undefined {
  if (!id) return undefined;
  const lower = id.toLowerCase();
  return agentPrograms.find((program) => program.id === lower);
}

/**
 * The logo of a known program. Those with one color follow the text; those with filters are files, so
 * that a board with many of them draws each only once.
 */
export function ProgramLogo({ program, className }: { program: string; className?: string }) {
  const base = cn("block shrink-0", className);
  switch (program.toLowerCase()) {
    // Source: https://commons.wikimedia.org/wiki/File:Claude_AI_symbol.svg
    case "claude code":
      return (
        <svg
          aria-hidden="true"
          viewBox="0 0 100 100"
          fill="hsl(14.8, 63.1%, 59.6%)"
          className={base}
        >
          <path d="m19.6 66.5 19.7-11 .3-1-.3-.5h-1l-3.3-.2-11.2-.3L14 53l-9.5-.5-2.4-.5L0 49l.2-1.5 2-1.3 2.9.2 6.3.5 9.5.6 6.9.4L38 49.1h1.6l.2-.7-.5-.4-.4-.4L29 41l-10.6-7-5.6-4.1-3-2-1.5-2-.6-4.2 2.7-3 3.7.3.9.2 3.7 2.9 8 6.1L37 36l1.5 1.2.6-.4.1-.3-.7-1.1L33 25l-6-10.4-2.7-4.3-.7-2.6c-.3-1-.4-2-.4-3l3-4.2L28 0l4.2.6L33.8 2l2.6 6 4.1 9.3L47 29.9l2 3.8 1 3.4.3 1h.7v-.5l.5-7.2 1-8.7 1-11.2.3-3.2 1.6-3.8 3-2L61 2.6l2 2.9-.3 1.8-1.1 7.7L59 27.1l-1.5 8.2h.9l1-1.1 4.1-5.4 6.9-8.6 3-3.5L77 13l2.3-1.8h4.3l3.1 4.7-1.4 4.9-4.4 5.6-3.7 4.7-5.3 7.1-3.2 5.7.3.4h.7l12-2.6 6.4-1.1 7.6-1.3 3.5 1.6.4 1.6-1.4 3.4-8.2 2-9.6 2-14.3 3.3-.2.1.2.3 6.4.6 2.8.2h6.8l12.6 1 3.3 2 1.9 2.7-.3 2-5.1 2.6-6.8-1.6-16-3.8-5.4-1.3h-.8v.4l4.6 4.5 8.3 7.5L89 80.1l.5 2.4-1.3 2-1.4-.2-9.2-7-3.6-3-8-6.8h-.5v.7l1.8 2.7 9.8 14.7.5 4.5-.7 1.4-2.6 1-2.7-.6-5.8-8-6-9-4.7-8.2-.5.4-2.9 30.2-1.3 1.5-3 1.2-2.5-2-1.4-3 1.4-6.2 1.6-8 1.3-6.4 1.2-7.9.7-2.6v-.2H49L43 72l-9 12.3-7.2 7.6-1.7.7-3-1.5.3-2.8L24 86l10-12.8 6-7.9 4-4.6-.1-.5h-.3L17.2 77.4l-4.7.6-2-2 .2-3 1-1 8-5.5Z" />
        </svg>
      );

    // Source: https://github.com/lobehub/lobe-icons/blob/master/packages/static-svg/icons/codex.svg
    case "codex":
      return (
        <svg
          aria-hidden="true"
          viewBox="0 0 24 24"
          fill="currentColor"
          fillRule="evenodd"
          className={base}
        >
          <path
            clipRule="evenodd"
            d="M8.086.457a6.105 6.105 0 013.046-.415c1.333.153 2.521.72 3.564 1.7a.117.117 0 00.107.029c1.408-.346 2.762-.224 4.061.366l.063.03.154.076c1.357.703 2.33 1.77 2.918 3.198.278.679.418 1.388.421 2.126a5.655 5.655 0 01-.18 1.631.167.167 0 00.04.155 5.982 5.982 0 011.578 2.891c.385 1.901-.01 3.615-1.183 5.14l-.182.22a6.063 6.063 0 01-2.934 1.851.162.162 0 00-.108.102c-.255.736-.511 1.364-.987 1.992-1.199 1.582-2.962 2.462-4.948 2.451-1.583-.008-2.986-.587-4.21-1.736a.145.145 0 00-.14-.032c-.518.167-1.04.191-1.604.185a5.924 5.924 0 01-2.595-.622 6.058 6.058 0 01-2.146-1.781c-.203-.269-.404-.522-.551-.821a7.74 7.74 0 01-.495-1.283 6.11 6.11 0 01-.017-3.064.166.166 0 00.008-.074.115.115 0 00-.037-.064 5.958 5.958 0 01-1.38-2.202 5.196 5.196 0 01-.333-1.589 6.915 6.915 0 01.188-2.132c.45-1.484 1.309-2.648 2.577-3.493.282-.188.55-.334.802-.438.286-.12.573-.22.861-.304a.129.129 0 00.087-.087A6.016 6.016 0 015.635 2.31C6.315 1.464 7.132.846 8.086.457zm-.804 7.85a.848.848 0 00-1.473.842l1.694 2.965-1.688 2.848a.849.849 0 001.46.864l1.94-3.272a.849.849 0 00.007-.854l-1.94-3.393zm5.446 6.24a.849.849 0 000 1.695h4.848a.849.849 0 000-1.696h-4.848z"
          />
        </svg>
      );

    // Source: https://antigravity.google/favicon.svg
    case "antigravity":
      return <img src={antigravityLogo} alt="" className={base} />;

    // Source: https://github.com/glincker/thesvg/blob/main/public/icons/gemini-cli/default.svg
    case "gemini cli":
      return <img src={geminiLogo} alt="" className={base} />;

    // Source: https://opencode.ai/brand, the square logos for light and for dark
    case "opencode":
      return (
        <svg aria-hidden="true" viewBox="0 0 300 300" fill="none" className={base}>
          <path d="M210 240H90V120H210V240Z" className="fill-[#D2D2D2] dark:fill-[#4B4B4B]" />
          <path
            d="M210 60H90V240H210V60ZM270 300H30V0H270V300Z"
            className="fill-[#1F1F1F] dark:fill-[#EEEEEE]"
          />
        </svg>
      );

    // Source: https://github.com/simple-icons/simple-icons/blob/develop/icons/cursor.svg
    case "cursor":
      return (
        <svg aria-hidden="true" viewBox="0 0 24 24" fill="currentColor" className={base}>
          <path d="M11.503.131 1.891 5.678a.84.84 0 0 0-.42.726v11.188c0 .3.162.575.42.724l9.609 5.55a1 1 0 0 0 .998 0l9.61-5.55a.84.84 0 0 0 .42-.724V6.404a.84.84 0 0 0-.42-.726L12.497.131a1.01 1.01 0 0 0-.996 0M2.657 6.338h18.55c.263 0 .43.287.297.515L12.23 22.918c-.062.107-.229.064-.229-.06V12.335a.59.59 0 0 0-.295-.51l-9.11-5.257c-.109-.063-.064-.23.061-.23" />
        </svg>
      );

    // Source: https://commons.wikimedia.org/wiki/File:Visual_Studio_Code_1.35_icon.svg
    case "vs code":
      return <img src={codeLogo} alt="" className={base} />;

    // Source: https://github.com/simple-icons/simple-icons/blob/develop/icons/cline.svg
    case "cline":
      return (
        <svg aria-hidden="true" viewBox="0 0 24 24" fill="currentColor" className={base}>
          <path d="m23.365 13.556-1.442-2.895V8.994c0-2.764-2.218-5.002-4.954-5.002h-2.464c.178-.367.276-.779.276-1.213A2.77 2.77 0 0 0 12.018 0a2.77 2.77 0 0 0-2.763 2.779c0 .434.098.846.276 1.213H7.067c-2.736 0-4.954 2.238-4.954 5.002v1.667L.64 13.549c-.149.29-.149.636 0 .927l1.472 2.855v1.667C2.113 21.762 4.33 24 7.067 24h9.902c2.736 0 4.954-2.238 4.954-5.002V17.33l1.44-2.865c.143-.286.143-.622.002-.91m-12.854 2.36a2.27 2.27 0 0 1-2.261 2.273 2.27 2.27 0 0 1-2.261-2.273v-4.042A2.27 2.27 0 0 1 8.249 9.6a2.267 2.267 0 0 1 2.262 2.274zm7.285 0a2.27 2.27 0 0 1-2.26 2.273 2.27 2.27 0 0 1-2.262-2.273v-4.042A2.267 2.267 0 0 1 15.535 9.6a2.267 2.267 0 0 1 2.261 2.274z" />
        </svg>
      );

    // Source: https://github.com/RooCodeInc/Roo-Code/blob/main/src/assets/icons/icon.svg
    case "roo code":
      return (
        <svg aria-hidden="true" viewBox="0 0 96 96" fill="currentColor" className={base}>
          <path d="M78.99,21.9l-1.73,6.24c-.09.33-.44.52-.77.42l-28.11-8.71c-.19-.06-.41-.02-.56.11l-28.95,23.22c-.08.07-.18.11-.29.13l-17.25,2.66c-.31.05-.53.32-.52.63l.11,2.47c.01.31.26.56.57.58l20.08,1.23c.11,0,.22-.02.31-.06l14.64-7.4c.21-.11.46-.08.64.06l9.37,7.03c.16.12.25.3.24.49l-.09,11.65c0,.13.04.25.11.35l14.74,21.15c.11.16.3.26.5.26h5.03c.46,0,.76-.5.54-.9l-10.87-19.92c-.1-.18-.1-.4,0-.58l5.51-10.48c.06-.11.15-.2.26-.26l19.56-9.92c.2-.1.43-.09.62.04l5.6,3.73c.1.07.22.1.34.1h5.15c.48,0,.77-.52.52-.93l-14.2-23.52c-.28-.46-.97-.36-1.11.15Z" />
        </svg>
      );

    // Source: https://github.com/simple-icons/simple-icons/blob/develop/icons/zedindustries.svg
    case "zed":
      return (
        <svg aria-hidden="true" viewBox="0 0 24 24" fill="currentColor" className={base}>
          <path d="M2.25 1.5a.75.75 0 0 0-.75.75v16.5H0V2.25A2.25 2.25 0 0 1 2.25 0h20.095c1.002 0 1.504 1.212.795 1.92L10.764 14.298h3.486V12.75h1.5v1.922a1.125 1.125 0 0 1-1.125 1.125H9.264l-2.578 2.578h11.689V9h1.5v9.375a1.5 1.5 0 0 1-1.5 1.5H5.185L2.562 22.5H21.75a.75.75 0 0 0 .75-.75V5.25H24v16.5A2.25 2.25 0 0 1 21.75 24H1.655C.653 24 .151 22.788.86 22.08L13.19 9.75H9.75v1.5h-1.5V9.375A1.125 1.125 0 0 1 9.375 8.25h5.314l2.625-2.625H5.625V15h-1.5V5.625a1.5 1.5 0 0 1 1.5-1.5h13.19L21.438 1.5z" />
        </svg>
      );

    default:
      return null;
  }
}
