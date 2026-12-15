import { mount } from "svelte";
import App from "./App.svelte";
import "@fontsource-variable/figtree/wght.css"; // self-hosted, served from /assets (CSP: self)
import "./lib/tokens.css";

mount(App, { target: document.getElementById("app")! });
