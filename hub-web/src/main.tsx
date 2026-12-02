import "@blueprintjs/core/lib/css/blueprint.css";
import "@blueprintjs/icons/lib/css/blueprint-icons.css";
import { Classes } from "@blueprintjs/core";
import "@fontsource/inter/400.css";
import "@fontsource/inter/600.css";
import "@fontsource/jetbrains-mono/400.css";
import "@fontsource/jetbrains-mono/700.css";
import "@xterm/xterm/css/xterm.css";
import { IconoirProvider } from "iconoir-react";
import "./theme.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";

// Dark on the body, so popovers and menus rendered outside the app are dark too.
document.body.classList.add(Classes.DARK);

// xterm measures its cell size when a terminal opens, so the terminal font must be loaded first.
const render = () =>
  createRoot(document.getElementById("root")!).render(
    <StrictMode>
      <IconoirProvider iconProps={{ width: 16, height: 16, strokeWidth: 1.5 }}>
        <App />
      </IconoirProvider>
    </StrictMode>,
  );
document.fonts.load('12px "JetBrains Mono"').finally(render);
