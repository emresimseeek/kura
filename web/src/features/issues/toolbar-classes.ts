// The form of the toolbar above every view of issues, also while the view loads.

export const toolbarSearchClass = "@xl:w-60";

/** Below the rest where there is little room, and one line to scroll where there is least. */
export const chipLine =
  "no-scrollbar @max-xl:-mx-3 @max-xl:-my-1 order-last flex w-full flex-wrap gap-2 @max-xl:w-[calc(100%+1.5rem)] @max-xl:flex-nowrap @max-xl:overflow-x-auto @max-xl:px-3 @max-xl:py-1 @max-xl:*:shrink-0";
export const toolbarChipsClass = `${chipLine} @4xl:order-none @4xl:w-auto @4xl:min-w-0 @4xl:flex-1`;

/** The bar of a screen that has a time in view. */
export const leadBarClass =
  "flex min-h-12 shrink-0 flex-wrap items-center gap-x-3 gap-y-2 border-b px-(--gutter) py-2 @4xl:gap-x-4";
export const leadToolsClass = "@max-xl:gap-0";
/** The label of the saved filters, which gives way first. */
export const savedLabelClass = "max-w-40 truncate @max-2xl:sr-only";
