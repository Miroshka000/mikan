import { useEffect } from "react";

const BAR_HEIGHT = "44px";

/** The strips over the shell, each with the part of --bar-h (app.css) it takes. */
const HEIGHT_VAR = { support: "--support-bar-h", devMode: "--dev-mode-bar-h" } as const;

/** Makes room for a strip across the top while it is shown: the sidebar, the sticky bars and the strips below it start lower. */
export function useBarHeight(bar: keyof typeof HEIGHT_VAR): void {
  useEffect(() => {
    const root = document.documentElement.style;
    root.setProperty(HEIGHT_VAR[bar], BAR_HEIGHT);
    return () => {
      root.removeProperty(HEIGHT_VAR[bar]);
    };
  }, [bar]);
}
