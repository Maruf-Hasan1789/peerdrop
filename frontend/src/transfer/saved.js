import {OpenReceived, ShowReceived} from "../../wailsjs/go/app/App";
import {escapeHtml, showToast} from "../utils/utils";

const ACTIONS = {
    open: {icon: "open_in_new", label: "Open", run: OpenReceived},
    show: {icon: "folder_open", label: "Show in folder", run: ShowReceived},
};

/**
 * Buttons for a received item that was saved. Only some types of files can be
 * opened directly; the app decides which.
 */
export function savedButtonsHtml(savedId, openable, name) {
    return (openable ? ["open", "show"] : ["show"]).map(action => {
        const {icon, label} = ACTIONS[action];
        return `<button type="button" class="row-dismiss" data-saved-action="${action}" data-saved-id="${escapeHtml(savedId)}"
                    title="${label}" aria-label="${label}: ${escapeHtml(name)}">
                    <svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#${icon}"></use></svg>
                </button>`;
    }).join("");
}

document.addEventListener("click", async (e) => {
    const btn = e.target.closest?.("[data-saved-action]");
    if (!btn) return;
    const {label, run} = ACTIONS[btn.dataset.savedAction];
    btn.disabled = true;
    try {
        await run(btn.dataset.savedId);
    } catch (err) {
        showToast(`${label} didn't work`, String(err?.message ?? err), "error");
    }
    btn.disabled = false;
});
