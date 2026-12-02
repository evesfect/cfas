import js from "@eslint/js";
import reactHooks from "eslint-plugin-react-hooks";
import globals from "globals";
import tseslint from "typescript-eslint";

export default tseslint.config(
  { ignores: ["dist", "src/api.gen.ts"] },
  {
    files: ["**/*.{ts,tsx}"],
    extends: [js.configs.recommended, ...tseslint.configs.recommended],
    languageOptions: { globals: globals.browser },
    plugins: { "react-hooks": reactHooks },
    rules: {
      ...reactHooks.configs.recommended.rules,
      // Icons are iconoir's outline set (HUB-UI-PLAN.md §1).
      "no-restricted-imports": [
        "error",
        {
          paths: [
            { name: "@blueprintjs/icons", message: "Use an icon from iconoir-react/regular." },
            { name: "iconoir-react/solid", message: "Icons are the outline set: iconoir-react/regular." },
          ],
          patterns: [{ regex: "^iconoir-react$", importNamePattern: "^(?!IconoirProvider$)", message: "Icons come from iconoir-react/regular." }],
        },
      ],
      "no-restricted-syntax": [
        "error",
        { selector: "JSXAttribute[name.name='icon'] > Literal", message: "Pass an iconoir-react/regular icon element, not a Blueprint icon name." },
      ],
    },
  },
);
