import type { ReactNode } from "react";

interface NoticeProps {
  icon: ReactNode;
  text: ReactNode;
  children?: ReactNode;
}

/** A line on top of a page that changes how it is read, with the buttons for it. */
export function Notice({ icon, text, children }: NoticeProps) {
  return (
    <div
      role="status"
      className="mb-4 flex flex-wrap items-center gap-2 rounded-lg border bg-muted/50 px-3 py-2 [&>svg]:size-4 [&>svg]:shrink-0"
    >
      {icon}
      <p className="min-w-0 flex-1">{text}</p>
      {children}
    </div>
  );
}
