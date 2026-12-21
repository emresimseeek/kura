import { createElement, Fragment, type ReactNode } from "react";

/** Children by position, which is what they are here. */
export const inOrder = (nodes: ReactNode[]) => createElement(Fragment, null, ...nodes);
