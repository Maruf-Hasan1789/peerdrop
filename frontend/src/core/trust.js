// Pairing dialog, and the trusted devices in Settings.
import {EventsOn, WindowShow, WindowUnminimise} from "../../wailsjs/runtime";
import {
    AnswerPairing, GetTrustedDevices, PairDevice, RemoveTrustedDevice, SetAutoAccept,
} from "../../wailsjs/go/app/App";
import {escapeHtml, initialsOf, showToast} from "../utils/utils";
import {closeModal, openModal} from "./modal";

const MODAL_ID = "pairing-modal";
const confirmBtn = document.getElementById("pairing-confirm");
const cancelBtn = document.getElementById("pairing-cancel");
const waiting = document.getElementById("pairing-waiting");
const question = document.getElementById("pairing-question");
const list = document.getElementById("trusted-list");
const emptyHint = document.getElementById("trusted-empty");

let current = null; // the pairing on screen

/** Asks a device to pair. The dialog opens once there is a code to compare. */
export async function startPairing(peerId) {
    try {
        await PairDevice(peerId);
    } catch (err) {
        showToast("Couldn't pair", String(err?.message ?? err), "error");
    }
}

EventsOn("pairing-code", (pairing) => {
    current = pairing;
    const name = pairing.user_name;
    const avatar = document.getElementById("pairing-avatar");
    avatar.textContent = initialsOf(name);
    document.getElementById("pairing-title").textContent =
        pairing.incoming ? `${name} wants to pair` : `Pair with ${name}`;
    const code = document.getElementById("pairing-code");
    code.textContent = `${pairing.code.slice(0, 3)} ${pairing.code.slice(3)}`;
    code.setAttribute("aria-label", pairing.code.split("").join(" "));
    document.getElementById("pairing-lookalike").hidden = !pairing.lookalike;
    question.hidden = false;
    waiting.hidden = true;
    waiting.textContent = `Waiting for ${name} to confirm…`;
    confirmBtn.disabled = false;
    cancelBtn.disabled = false;
    if (pairing.incoming) {
        try {
            WindowUnminimise();
            WindowShow();
        } catch (e) {
            console.warn("Could not focus window", e);
        }
    }
    // Not on the confirm button: a stray Enter must not trust anyone.
    openModal(MODAL_ID, {
        focus: "#pairing-cancel",
        returnFocus: pairing.incoming ? undefined : document.getElementById("clear-selection"),
    });
});

EventsOn("pairing-ended", ({id, user_name, ok, message}) => {
    if (current?.id === id) {
        current = null;
        closeModal(MODAL_ID);
    }
    if (ok) {
        showToast(`${user_name} is now trusted`, "You can change this in Settings.", "success");
    } else if (message) {
        showToast("Not paired", message, "error");
    }
});

confirmBtn.addEventListener("click", () => {
    if (!current) return;
    confirmBtn.disabled = true;
    question.hidden = true;
    waiting.hidden = false;
    cancelBtn.focus();
    AnswerPairing(current.id, true);
});

cancelBtn.addEventListener("click", () => {
    if (!current) return;
    confirmBtn.disabled = true;
    cancelBtn.disabled = true;
    AnswerPairing(current.id, false);
});

// --- Settings ---

export async function loadTrustedDevices() {
    try {
        const devices = (await GetTrustedDevices()) || [];
        list.replaceChildren(...devices.map(deviceRow));
        list.hidden = devices.length === 0;
        emptyHint.hidden = devices.length > 0;
    } catch (err) {
        console.error("Failed to load trusted devices:", err);
    }
}

function deviceRow(device) {
    const row = document.createElement("div");
    row.className = "setting-row trusted-row";
    const name = escapeHtml(device.name);
    const paired = new Date(device.paired_at).toLocaleDateString(undefined, {dateStyle: "medium"});
    row.innerHTML = `
        <div class="peer-avatar trusted-avatar" aria-hidden="true">${escapeHtml(initialsOf(device.name))}</div>
        <div class="setting-info">
            <span class="setting-label">${name}</span>
            <p class="setting-description">Paired ${escapeHtml(paired)}</p>
        </div>
        <label class="trusted-auto">
            <span>Accept without asking</span>
            <span class="switch">
                <input type="checkbox" role="switch" aria-label="Accept files from ${name} without asking"${device.auto_accept ? " checked" : ""}>
                <span class="switch-track" aria-hidden="true"></span>
            </span>
        </label>
        <button type="button" class="icon-btn icon-btn-sm" title="Remove ${name}" aria-label="Remove ${name}">
            <svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#delete"></use></svg>
        </button>`;

    const toggle = row.querySelector("input");
    toggle.addEventListener("change", async () => {
        try {
            await SetAutoAccept(device.id, toggle.checked);
        } catch (err) {
            console.error("Failed to change a trusted device", err);
            toggle.checked = !toggle.checked;
            showToast("Couldn't save your choice", "Please try again.", "error");
        }
    });
    row.querySelector("button").addEventListener("click", async () => {
        try {
            await RemoveTrustedDevice(device.id);
            showToast(`${device.name} is no longer trusted`, "Pair again to undo this.", "info");
        } catch (err) {
            console.error("Failed to remove a trusted device", err);
            showToast("Couldn't remove the device", "Please try again.", "error");
        }
    });
    return row;
}

EventsOn("trust-changed", loadTrustedDevices);
loadTrustedDevices();
