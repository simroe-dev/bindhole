import js from "@eslint/js";
import prettier from "eslint-config-prettier";
import vue from "eslint-plugin-vue";
import { defineConfig, globalIgnores } from "eslint/config";
import ts from "typescript-eslint";

export default defineConfig(
  // The last two are written by the engine, see make web-answers.
  globalIgnores(["dist/", "tests/api-answers.ts", "tests/record-types.ts"]),
  js.configs.recommended,
  {
    files: ["**/*.ts", "**/*.vue"],
    extends: [ts.configs.recommendedTypeChecked],
    languageOptions: {
      parserOptions: {
        projectService: true,
        extraFileExtensions: [".vue"],
      },
    },
  },
  vue.configs["flat/recommended"],
  {
    files: ["**/*.vue"],
    languageOptions: { parserOptions: { parser: ts.parser } },
    rules: {
      "no-undef": "off", // TypeScript finds these, and knows the browser
    },
  },
  prettier, // has the last word, as it turns off the rules about layout
);
