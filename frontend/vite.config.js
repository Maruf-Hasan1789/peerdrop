import {readFileSync} from "node:fs";

// The version is set in one place: productVersion in wails.json.
const wails = JSON.parse(readFileSync(new URL("../wails.json", import.meta.url), "utf8"));

export default {
    plugins: [{
        name: "app-version",
        transformIndexHtml: (html) => html.replaceAll("%APP_VERSION%", wails.info.productVersion),
    }],
};
