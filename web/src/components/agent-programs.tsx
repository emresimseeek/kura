import { useId } from "react";
import { cn } from "@/lib/utils";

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

/** Official SVG mark for a known agent program, rendered inline without external requests. */
export function ProgramLogo({ program, className }: { program: string; className?: string }) {
  const uid = useId();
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
    case "antigravity": {
      const m = `${uid}-ag-m`;
      const f = (n: number) => `${uid}-ag-f${n}`;
      return (
        <svg aria-hidden="true" viewBox="12 12 112 112" fill="none" className={base}>
          <g transform="translate(12 10)">
            <path
              d="M89.6992 93.695C94.3659 97.195 101.366 94.8617 94.9492 88.445C75.6992 69.7783 79.7825 18.445 55.8659 18.445C31.9492 18.445 36.0325 69.7783 16.7825 88.445C9.78251 95.445 17.3658 97.195 22.0325 93.695C40.1159 81.445 38.9492 59.8617 55.8659 59.8617C72.7825 59.8617 71.6159 81.445 89.6992 93.695Z"
              fill="#3186FF"
            />
            <mask
              id={m}
              style={{ maskType: "alpha" }}
              maskUnits="userSpaceOnUse"
              x="13"
              y="18"
              width="85"
              height="78"
            >
              <path
                d="M89.6992 93.695C94.3659 97.195 101.366 94.8617 94.9492 88.445C75.6992 69.7783 79.7825 18.445 55.8659 18.445C31.9492 18.445 36.0325 69.7783 16.7825 88.445C9.78251 95.445 17.3658 97.195 22.0325 93.695C40.1159 81.445 38.9492 59.8617 55.8659 59.8617C72.7825 59.8617 71.6159 81.445 89.6992 93.695Z"
                fill="white"
              />
            </mask>
            <g mask={`url(#${m})`}>
              <g filter={`url(#${f(0)})`}>
                <ellipse
                  cx="22.7873"
                  cy="26.8098"
                  rx="22.7873"
                  ry="26.8098"
                  transform="matrix(-0.112784 0.99362 -0.99362 -0.112781 66.2473 -15.5344)"
                  fill="#FFE432"
                />
              </g>
              <g filter={`url(#${f(1)})`}>
                <ellipse
                  cx="96.491"
                  cy="35.1231"
                  rx="29.5007"
                  ry="30.1492"
                  transform="rotate(76.9243 96.491 35.1231)"
                  fill="#FC413D"
                />
              </g>
              <g filter={`url(#${f(2)})`}>
                <ellipse
                  cx="9.02988"
                  cy="41.6647"
                  rx="30.832"
                  ry="39.9417"
                  transform="rotate(74.1257 9.02988 41.6647)"
                  fill="#00B95C"
                />
              </g>
              <g filter={`url(#${f(3)})`}>
                <ellipse
                  cx="11.2212"
                  cy="42.8915"
                  rx="30.22"
                  ry="33.2695"
                  transform="rotate(45.6065 11.2212 42.8915)"
                  fill="#00B95C"
                />
              </g>
              <g filter={`url(#${f(4)})`}>
                <ellipse
                  cx="75.7546"
                  cy="104.822"
                  rx="29.0177"
                  ry="27.943"
                  transform="rotate(76.9243 75.7546 104.822)"
                  fill="#3186FF"
                />
              </g>
              <g filter={`url(#${f(5)})`}>
                <ellipse
                  cx="33.5661"
                  cy="35.4043"
                  rx="33.5661"
                  ry="35.4043"
                  transform="matrix(-0.409539 0.912293 -0.912294 -0.409537 101.25 -15.1674)"
                  fill="#FBBC04"
                />
              </g>
              <g filter={`url(#${f(6)})`}>
                <path
                  d="M2.56802 149.695C-15.8116 142.48 15.5987 83.1163 23.4093 63.2203C31.22 43.3244 52.4514 33.0447 70.831 40.26C89.2107 47.4753 110.996 87.2162 103.185 107.112C95.3742 127.008 20.9477 156.91 2.56802 149.695Z"
                  fill="#3186FF"
                />
              </g>
              <g filter={`url(#${f(7)})`}>
                <path
                  d="M113.934 75.8079C109.013 81.5509 96.1724 78.6224 85.253 69.2667C74.3335 59.911 69.4704 47.6711 74.391 41.928C79.3116 36.185 92.1525 39.1136 103.072 48.4692C113.991 57.8249 118.855 70.0648 113.934 75.8079Z"
                  fill="#749BFF"
                />
              </g>
              <g filter={`url(#${f(8)})`}>
                <ellipse
                  cx="92.611"
                  cy="23.7962"
                  rx="44.2411"
                  ry="27.5016"
                  transform="rotate(34.0763 92.611 23.7962)"
                  fill="#FC413D"
                />
              </g>
              <g filter={`url(#${f(9)})`}>
                <ellipse
                  cx="23.4949"
                  cy="29.5887"
                  rx="23.7071"
                  ry="13.7869"
                  transform="rotate(112.516 23.4949 29.5887)"
                  fill="#FFEE48"
                />
              </g>
            </g>
          </g>
          <defs>
            <filter
              id={f(0)}
              x="2.49348"
              y="-26.5423"
              width="69.0899"
              height="61.2525"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="3.89034" />
            </filter>
            <filter
              id={f(1)}
              x="28.7524"
              y="-32.0333"
              width="135.477"
              height="134.313"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="18.8078" />
            </filter>
            <filter
              id={f(2)}
              x="-62.2884"
              y="-21.9253"
              width="142.637"
              height="127.18"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="15.9884" />
            </filter>
            <filter
              id={f(3)}
              x="-52.5697"
              y="-20.8346"
              width="127.582"
              height="127.452"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="15.9884" />
            </filter>
            <filter
              id={f(4)}
              x="17.3619"
              y="45.4646"
              width="116.786"
              height="118.715"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="15.1937" />
            </filter>
            <filter
              id={f(5)}
              x="-7.44765"
              y="-60.4737"
              width="125.303"
              height="122.858"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="13.7698" />
            </filter>
            <filter
              id={f(6)}
              x="-27.7086"
              y="13.3597"
              width="157.119"
              height="162.029"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="12.297" />
            </filter>
            <filter
              id={f(7)}
              x="50.4638"
              y="16.981"
              width="87.3973"
              height="83.7738"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="11.0036" />
            </filter>
            <filter
              id={f(8)}
              x="34.2604"
              y="-28.457"
              width="116.701"
              height="104.506"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="9.29385" />
            </filter>
            <filter
              id={f(9)}
              x="-15.1522"
              y="-15.9493"
              width="77.2941"
              height="91.076"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feGaussianBlur stdDeviation="11.5027" />
            </filter>
          </defs>
        </svg>
      );
    }

    // Source: https://cdn.jsdelivr.net/gh/glincker/thesvg@main/public/icons/gemini-cli/default.svg
    case "gemini cli": {
      const a = `${uid}-gc-a`;
      const b = `${uid}-gc-b`;
      return (
        <svg aria-hidden="true" viewBox="0 0 256 256" fill="none" className={base}>
          <path
            fill={`url(#${a})`}
            d="M45.8.09h164.1c25.35 0 45.83 20.72 45.83 46.3v163.1c0 25.58-21 46.33-46.48 46.33H46.05c-25.48 0-45.99-21.16-45.99-46.3V46.62C.06 20.85 20.81.1 45.82.1z"
          />
          <path
            fill="#1F1D2E"
            d="M46.82 14.06h161.9c18.49 0 32.5 15.43 32.5 33.06v161.8c0 18.33-14.53 32.49-32.56 32.49H46.96c-18.03 0-32.86-13.85-32.86-32.27V46.74c0-17.66 14.43-32.61 32.76-32.61z"
          />
          <path
            fill={`url(#${b})`}
            d="m76.93 62.08 102.2 49.64v38.76l-102.4 49.43v-28.46l82.28-40.62-82.06-39.3V62.08z"
          />
          <defs>
            <linearGradient
              id={a}
              x1="10.83"
              x2="245.5"
              y1="24.31"
              y2="238.7"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0" stopColor="#0083FF" />
              <stop offset=".23" stopColor="#2384FF" />
              <stop offset=".41" stopColor="#0186FF" />
              <stop offset=".59" stopColor="#A774DB" />
              <stop offset=".83" stopColor="#E0597A" />
              <stop offset="1" stopColor="#E0597A" />
            </linearGradient>
            <linearGradient
              id={b}
              x1="71.54"
              x2="162.7"
              y1="100.5"
              y2="151.2"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0" stopColor="#0186FF" />
              <stop offset=".5" stopColor="#0186FF" />
              <stop offset=".96" stopColor="#B878D6" />
            </linearGradient>
          </defs>
        </svg>
      );
    }

    // Source: https://opencode.ai/favicon.svg
    case "opencode":
      return (
        <svg aria-hidden="true" viewBox="0 0 512 512" fill="none" className={base}>
          <rect width="512" height="512" rx="64" fill="#131010" />
          <path d="M320 224V352H192V224H320Z" fill="#5A5858" />
          <path
            fillRule="evenodd"
            clipRule="evenodd"
            d="M384 416H128V96H384V416ZM320 160H192V352H320V160Z"
            fill="white"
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
    case "vs code": {
      const m = `${uid}-vsc-m`;
      const f0 = `${uid}-vsc-f0`;
      const f1 = `${uid}-vsc-f1`;
      const g = `${uid}-vsc-g`;
      return (
        <svg aria-hidden="true" viewBox="0 0 100 100" fill="none" className={base}>
          <mask
            id={m}
            style={{ maskType: "alpha" }}
            maskUnits="userSpaceOnUse"
            x="0"
            y="0"
            width="100"
            height="100"
          >
            <path
              fillRule="evenodd"
              clipRule="evenodd"
              d="M70.9119 99.3171C72.4869 99.9307 74.2828 99.8914 75.8725 99.1264L96.4608 89.2197C98.6242 88.1787 100 85.9892 100 83.5872V16.4133C100 14.0113 98.6243 11.8218 96.4609 10.7808L75.8725 0.873756C73.7862 -0.130129 71.3446 0.11576 69.5135 1.44695C69.252 1.63711 69.0028 1.84943 68.769 2.08341L29.3551 38.0415L12.1872 25.0096C10.589 23.7965 8.35363 23.8959 6.86933 25.2461L1.36303 30.2549C-0.452552 31.9064 -0.454633 34.7627 1.35853 36.417L16.2471 50.0001L1.35853 63.5832C-0.454633 65.2374 -0.452552 68.0938 1.36303 69.7453L6.86933 74.7541C8.35363 76.1043 10.589 76.2037 12.1872 74.9905L29.3551 61.9587L68.769 97.9167C69.3925 98.5406 70.1246 99.0104 70.9119 99.3171ZM75.0152 27.2989L45.1091 50.0001L75.0152 72.7012V27.2989Z"
              fill="white"
            />
          </mask>
          <g mask={`url(#${m})`}>
            <path
              d="M96.4614 10.7962L75.8569 0.875542C73.4719 -0.272773 70.6217 0.211611 68.75 2.08333L1.29858 63.5832C-0.515693 65.2373 -0.513607 68.0937 1.30308 69.7452L6.81272 74.754C8.29793 76.1042 10.5347 76.2036 12.1338 74.9905L93.3609 13.3699C96.086 11.3026 100 13.2462 100 16.6667V16.4275C100 14.0265 98.6246 11.8378 96.4614 10.7962Z"
              fill="#0065A9"
            />
            <g filter={`url(#${f0})`}>
              <path
                d="M96.4614 89.2038L75.8569 99.1245C73.4719 100.273 70.6217 99.7884 68.75 97.9167L1.29858 36.4169C-0.515693 34.7627 -0.513607 31.9063 1.30308 30.2548L6.81272 25.246C8.29793 23.8958 10.5347 23.7964 12.1338 25.0095L93.3609 86.6301C96.086 88.6974 100 86.7538 100 83.3334V83.5726C100 85.9735 98.6246 88.1622 96.4614 89.2038Z"
                fill="#007ACC"
              />
            </g>
            <g filter={`url(#${f1})`}>
              <path
                d="M75.8578 99.1263C73.4721 100.274 70.6219 99.7885 68.75 97.9166C71.0564 100.223 75 98.5895 75 95.3278V4.67213C75 1.41039 71.0564 -0.223106 68.75 2.08329C70.6219 0.211402 73.4721 -0.273666 75.8578 0.873633L96.4587 10.7807C98.6234 11.8217 100 14.0112 100 16.4132V83.5871C100 85.9891 98.6234 88.1786 96.4586 89.2196L75.8578 99.1263Z"
                fill="#1F9CF0"
              />
            </g>
            <g style={{ mixBlendMode: "overlay" }} opacity="0.25">
              <path
                fillRule="evenodd"
                clipRule="evenodd"
                d="M70.8511 99.3171C72.4261 99.9306 74.2221 99.8913 75.8117 99.1264L96.4 89.2197C98.5634 88.1787 99.9392 85.9892 99.9392 83.5871V16.4133C99.9392 14.0112 98.5635 11.8217 96.4001 10.7807L75.8117 0.873695C73.7255 -0.13019 71.2838 0.115699 69.4527 1.44688C69.1912 1.63705 68.942 1.84937 68.7082 2.08335L29.2943 38.0414L12.1264 25.0096C10.5283 23.7964 8.29285 23.8959 6.80855 25.246L1.30225 30.2548C-0.513334 31.9064 -0.515415 34.7627 1.29775 36.4169L16.1863 50L1.29775 63.5832C-0.515415 65.2374 -0.513334 68.0937 1.30225 69.7452L6.80855 74.754C8.29285 76.1042 10.5283 76.2036 12.1264 74.9905L29.2943 61.9586L68.7082 97.9167C69.3317 98.5405 70.0638 99.0104 70.8511 99.3171ZM74.9544 27.2989L45.0483 50L74.9544 72.7012V27.2989Z"
                fill={`url(#${g})`}
              />
            </g>
          </g>
          <defs>
            <filter
              id={f0}
              x="-8.39411"
              y="15.8291"
              width="116.727"
              height="92.2456"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feFlood floodOpacity="0" result="BackgroundImageFix" />
              <feColorMatrix
                in="SourceAlpha"
                type="matrix"
                values="0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 127 0"
              />
              <feOffset />
              <feGaussianBlur stdDeviation="4.16667" />
              <feColorMatrix type="matrix" values="0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0.25 0" />
              <feBlend mode="overlay" in2="BackgroundImageFix" result="effect1_dropShadow" />
              <feBlend mode="normal" in="SourceGraphic" in2="effect1_dropShadow" result="shape" />
            </filter>
            <filter
              id={f1}
              x="60.4167"
              y="-8.07558"
              width="47.9167"
              height="116.151"
              filterUnits="userSpaceOnUse"
              colorInterpolationFilters="sRGB"
            >
              <feFlood floodOpacity="0" result="BackgroundImageFix" />
              <feColorMatrix
                in="SourceAlpha"
                type="matrix"
                values="0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 127 0"
              />
              <feOffset />
              <feGaussianBlur stdDeviation="4.16667" />
              <feColorMatrix type="matrix" values="0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0.25 0" />
              <feBlend mode="overlay" in2="BackgroundImageFix" result="effect1_dropShadow" />
              <feBlend mode="normal" in="SourceGraphic" in2="effect1_dropShadow" result="shape" />
            </filter>
            <linearGradient
              id={g}
              x1="49.9392"
              y1="0.257812"
              x2="49.9392"
              y2="99.7423"
              gradientUnits="userSpaceOnUse"
            >
              <stop stopColor="white" />
              <stop offset="1" stopColor="white" stopOpacity="0" />
            </linearGradient>
          </defs>
        </svg>
      );
    }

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
