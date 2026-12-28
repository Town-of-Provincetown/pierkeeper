import fs from "node:fs";
import path from "node:path";
import { defineConfig, type Plugin } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

/**
 * Historical navigation study only. Current Tideline Console: docs/design-system/components/Console/.
 * Bundle mock.html into one self-contained HTML file at docs/designs/console-navigation/mockup.html
 * so anyone can open it directly over file:// without a server or Railway deploy.
 */
function singleFileMockPlugin(targetFile: string): Plugin {
  return {
    name: "pierkeeper-singlefile-mock",
    apply: "build",
    enforce: "post",
    generateBundle(_options, bundle) {
      const htmlAsset = bundle["mock.html"];
      if (!htmlAsset || htmlAsset.type !== "asset") return;

      const cssChunks: string[] = [];
      const jsChunks: string[] = [];

      for (const [fileName, item] of Object.entries(bundle)) {
        if (item.type === "asset" && fileName.endsWith(".css")) {
          cssChunks.push(String(item.source));
          delete bundle[fileName];
        } else if (item.type === "chunk" && item.isEntry) {
          jsChunks.push(item.code);
          delete bundle[fileName];
        }
      }

      const safeCss = cssChunks.join("\n").replace(/<\/style/gi, "<\\/style");
      const safeJs = jsChunks.join("\n").replace(/<\/script/gi, "<\\/script");

      const finalHtml = [
        "<!doctype html>",
        '<html lang="en">',
        "  <head>",
        '    <meta charset="UTF-8" />',
        '    <meta name="viewport" content="width=device-width, initial-scale=1.0" />',
        "    <title>PierKeeper Prototype — Console Navigation</title>",
        `    <style>\n${safeCss}\n</style>`,
        "  </head>",
        "  <body>",
        '    <div id="root"></div>',
        `    <script>\n${safeJs}\n</script>`,
        "  </body>",
        "</html>",
        "",
      ].join("\n");

      fs.mkdirSync(path.dirname(targetFile), { recursive: true });
      fs.writeFileSync(targetFile, finalHtml, "utf8");
      htmlAsset.source = finalHtml;
    },
    closeBundle() {
      fs.rmSync(path.resolve(import.meta.dirname, "dist-mock"), { recursive: true, force: true });
    },
  };
}

export default defineConfig({
  plugins: [
    react(),
    tailwindcss(),
    singleFileMockPlugin(
      path.resolve(import.meta.dirname, "../docs/designs/console-navigation/mockup.html"),
    ),
  ],
  resolve: {
    alias: [
      {
        find: /.*\/map\/LocationPicker(\.tsx)?$/,
        replacement: path.resolve(import.meta.dirname, "mock/stubs/LocationPicker.tsx"),
      },
      {
        find: /.*\/tenant\/ContextLink(\.tsx)?$/,
        replacement: path.resolve(import.meta.dirname, "mock/stubs/ContextLink.tsx"),
      },
    ],
  },
  build: {
    outDir: "dist-mock",
    emptyOutDir: true,
    cssCodeSplit: false,
    assetsInlineLimit: 1024 * 1024,
    rollupOptions: {
      input: path.resolve(import.meta.dirname, "mock.html"),
      output: {
        format: "iife",
        codeSplitting: false,
      },
    },
  },
});
