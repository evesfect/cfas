import { useState } from "react";

/** Runs hub API calls and keeps the last one's error to show. */
export function useAction() {
  const [error, setError] = useState<string>();
  const run = (call: () => Promise<unknown>) => {
    setError(undefined);
    call().catch((e: Error) => setError(e.message));
  };
  return { error, run };
}
