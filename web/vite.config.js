import { svelte } from "@sveltejs/vite-plugin-svelte";
export default { build: { outDir: "static/app" }, plugins: [svelte()] };
