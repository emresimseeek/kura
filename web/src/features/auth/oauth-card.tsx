import type { ReactNode } from "react";
import { ScrollArea } from "@/components/layout";

/** The card of the page on which a person lets a program in. */
export function OAuthCard({ children }: { children: ReactNode }) {
  return (
    <main className="flex h-full flex-col bg-background">
      <ScrollArea tabIndex={-1}>
        <div className="m-auto w-full max-w-[472px] p-4 sm:max-w-[488px] sm:p-6">
          <div className="w-full rounded-2xl border bg-card p-6 sm:p-8">{children}</div>
        </div>
      </ScrollArea>
    </main>
  );
}
