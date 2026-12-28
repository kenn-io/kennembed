import { mount } from "svelte";
import "@kenn-io/kit-ui/theme.css";
import { initTheme } from "@kenn-io/kit-ui";
import "@kenn-io/kit-ui/fonts.css";
import App from "./App.svelte";

initTheme();
mount(App, { target: document.querySelector("#app")! });
