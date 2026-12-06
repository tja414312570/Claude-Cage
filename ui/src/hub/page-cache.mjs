import { useEffect, useRef } from "react";

// Pages stay mounted once they have been opened, so switching between them is
// instant and keeps what the person was looking at. usePageShown runs onShow
// every time a page becomes the visible one again, after its first mount, so
// the page can bring its data up to date behind what it already shows.
export function usePageShown(active, onShow) {
  const shown = useRef(active);
  const handler = useRef(onShow);
  handler.current = onShow;
  useEffect(() => {
    if (active && !shown.current) handler.current();
    shown.current = active;
  }, [active]);
}
