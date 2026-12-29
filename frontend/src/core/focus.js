// Tells the app whether the window is in use: system notifications are only
// for when it is not.
import {SetWindowFocused} from "../../wailsjs/go/app/App";

const report = () => SetWindowFocused(document.hasFocus());

window.addEventListener("focus", report);
window.addEventListener("blur", report);
document.addEventListener("visibilitychange", report);
report();
