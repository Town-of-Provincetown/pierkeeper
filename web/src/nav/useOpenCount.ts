import { useCallback, useEffect, useState } from "react";
import { useLocation } from "react-router";
import { api } from "../auth/csrf";
import { ACTION_ITEMS_CHANGED } from "./useActionItems";

// useOpenCount reads the number of applications awaiting the harbormaster, for the nav
// badges. It reads again on navigation, focus, and action updates. Off when `enabled` is false.
export function useOpenCount(enabled: boolean): number {
  const { pathname, search } = useLocation();
  const [count, setCount] = useState(0);

  const load = useCallback(async () => {
    if (!enabled) {
      setCount(0);
      return;
    }
    try {
      const { data } = await api.GET("/admin/applications/open-count");
      setCount(data?.count ?? 0);
    } catch {
      /* badge counts are best-effort */
    }
  }, [enabled]);

  useEffect(() => {
    void load();
  }, [load, pathname, search]);

  useEffect(() => {
    const reload = () => void load();
    window.addEventListener(ACTION_ITEMS_CHANGED, reload);
    window.addEventListener("focus", reload);
    return () => {
      window.removeEventListener(ACTION_ITEMS_CHANGED, reload);
      window.removeEventListener("focus", reload);
    };
  }, [load]);

  return count;
}
