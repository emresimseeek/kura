import { useState } from "react";

/**
 * Keeps an item marked in a list whose items come from the server, so that Enter always chooses
 * something. Command itself only marks the first item while it filters on its own.
 * Give it the values of the items in their order and spread the answer on Command.
 */
export function useActiveItem(values: string[]) {
  const [active, setActive] = useState("");
  return {
    value: values.includes(active) ? active : (values[0] ?? ""),
    onValueChange: setActive,
  };
}
