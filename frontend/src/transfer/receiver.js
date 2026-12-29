import { EventsOn, WindowShow, WindowUnminimise } from "../../wailsjs/runtime";
import { escapeHtml, fileTypeOf, formatBytes, hueOf, initialsOf, showToast } from "../utils/utils";
import { closeModal, openModal } from "../core/modal";
import { createTransferRow, endRow, markRowDone, refreshTransfersPanel, removeRowAnimated, setRowProgress } from "./transfersPanel";
import { ReceiveFilePermission } from "../../wailsjs/go/app/App";
const receivingTransfers = new Map();




// Unanswered requests, oldest first. The first one is on screen.
const requests = [];

EventsOn("permission-request", (senderInfo) => {
    requests.push(senderInfo);
    if (requests.length === 1) showPermissionPopup(senderInfo);
});

EventsOn("permission-expired", ({transfer_id, user_name, reason}) => {
    if (!finishRequest(transfer_id)) return;
    const who = user_name || "a device";
    if (reason === "disconnected") {
        showToast("Request cancelled", `The connection to ${who} was lost.`, "info");
    } else {
        showToast("Request expired", `The files from ${who} were declined because nobody answered.`, "info");
    }
});

/** Takes a request off the queue and shows the next one, if any. */
function finishRequest(transferId) {
    const index = requests.findIndex(r => r.transfer_id === transferId);
    if (index === -1) return false;
    requests.splice(index, 1);
    if (index === 0) {
        closeModal("permission-modal");
        if (requests.length > 0) showPermissionPopup(requests[0]);
    }
    return true;
}

const PermissionMode = {
    Unspecified: 0,
    None: 1,
    Partial: 2,
    All: 3
};


function showPermissionPopup(sender) {
    const modal = document.getElementById("permission-modal");
    const fileList = modal.querySelector(".pm-files");
    const selectAll = document.getElementById("pm-select-all");
    const summary = document.getElementById("pm-selected-summary");
    const acceptBtn = document.getElementById("allow-btn");
    const acceptLabel = document.getElementById("allow-btn-label");
    const declineBtn = document.getElementById("deny-btn");
    const spaceLine = document.getElementById("permission-space");
    const spaceText = document.getElementById("permission-space-text");
    const files = sender.files || [];
    declineBtn.disabled = false;
    const senderName = sender.user_name || "A device";
    const totalBytes = files.reduce((sum, f) => sum + Number(f.file_size || 0), 0);
    const plural = (n) => `${n} file${n === 1 ? "" : "s"}`;

    // Header: sender avatar + headline
    const avatar = document.getElementById("permission-avatar");
    avatar.style.setProperty("--avatar-hue", hueOf(sender.id || senderName));
    avatar.textContent = initialsOf(senderName);
    document.getElementById("permission-title").textContent =
        `${senderName} wants to send you ${plural(files.length)}`;
    document.getElementById("permission-message").textContent =
        `${formatBytes(totalBytes)} in total · untick anything you don't want`;

    const trust = document.getElementById("permission-trust");
    const [icon, text, tone] = sender.trusted
        ? ["verified_user", "Trusted device", "is-trusted"]
        : sender.lookalike
            ? ["warning", "Same name as a device you trust, but a different device.", "is-warning"]
            : ["help", "Not verified. Anyone on your network can use this name.", ""];
    trust.className = `trust-line ${tone}`;
    trust.innerHTML = `<span class="material-symbols-outlined" aria-hidden="true">${icon}</span><span>${text}</span>`;

    // One checkbox per file, all ticked by default
    fileList.innerHTML = "";
    files.forEach(file => {
        const type = fileTypeOf(file.file_name);
        const li = document.createElement("li");
        li.className = "pm-file-item";
        li.innerHTML = `
            <label class="pm-file">
                <input type="checkbox" class="checkbox pm-check" data-file-id="${escapeHtml(String(file.id))}" checked>
                <span class="file-thumb tone-${type.tone}" aria-hidden="true">
                    <span class="material-symbols-outlined">${type.icon}</span>
                </span>
                <span class="pm-file-text">
                    <span class="pm-file-name" title="${escapeHtml(file.file_name)}">${escapeHtml(file.file_name)}</span>
                    <span class="pm-file-size">${formatBytes(file.file_size)}${file.received > 0 ? ` · ${formatBytes(file.received)} already here` : ""}</span>
                </span>
            </label>`;
        fileList.appendChild(li);
    });

    const checks = () => [...fileList.querySelectorAll(".pm-check")];

    function refresh() {
        const all = checks();
        const picked = all.filter(c => c.checked);
        const pickedFiles = files.filter(f => picked.some(c => c.dataset.fileId === String(f.id)));
        const pickedBytes = pickedFiles.reduce((sum, f) => sum + Number(f.file_size || 0), 0);
        const received = pickedFiles.reduce((sum, f) => sum + Number(f.received || 0), 0);

        // Only a warning: the system may be able to make room, e.g. by
        // emptying caches. If not, the transfer fails and cleans up.
        const free = Number(sender.free_space ?? -1);
        const need = pickedBytes - received;
        spaceLine.hidden = free < 0 || need <= free;
        if (!spaceLine.hidden) {
            const missing = `Not enough disk space: this needs ${formatBytes(need)}, and ${formatBytes(free)} is free.`;
            spaceText.textContent = all.length > 1 ? `${missing} Untick some items or make room.` : `${missing} Make room first.`;
        }
        selectAll.checked = picked.length === all.length && all.length > 0;
        selectAll.indeterminate = picked.length > 0 && picked.length < all.length;
        summary.textContent = `${picked.length} of ${all.length} selected · ${formatBytes(pickedBytes)}`;
        acceptBtn.disabled = picked.length === 0;
        acceptLabel.textContent = picked.length === all.length
            ? (all.length === 1 ? "Accept" : "Accept all")
            : `Accept ${picked.length}`;
    }

    fileList.onchange = refresh;
    selectAll.onchange = () => {
        checks().forEach(c => { c.checked = selectAll.checked; });
        refresh();
    };
    refresh();

    function finalizeAndSend(mode) {
        const state = {mode, files: {}};
        if (mode === PermissionMode.Partial) {
            checks().forEach(c => {
                // ids are numeric or string on the Go side; keep the original type
                const original = files.find(f => String(f.id) === c.dataset.fileId);
                state.files[original ? original.id : c.dataset.fileId] = c.checked;
            });
        }
        acceptBtn.disabled = true;
        declineBtn.disabled = true;
        ReceiveFilePermission(sender.id, sender.transfer_id, state)
            .catch(err => {
                console.error("Failed to send permission:", err);
                showToast("Couldn't answer the request", "The sender may have disconnected.", "error");
            })
            .finally(() => finishRequest(sender.transfer_id));
    }

    // .onclick overwrites handlers left by a previous request
    acceptBtn.onclick = () => {
        const all = checks();
        const picked = all.filter(c => c.checked).length;
        if (picked === 0) return;
        finalizeAndSend(picked === all.length ? PermissionMode.All : PermissionMode.Partial);
    };
    declineBtn.onclick = () => finalizeAndSend(PermissionMode.None);

    // Bring the window forward so the request isn't missed
    try {
        WindowUnminimise();
        WindowShow();
    } catch (e) {
        console.warn("Could not focus window", e);
    }
    openModal(modal, {focus: "#allow-btn"});
}

EventsOn("receiving-started", (payload) => {
    // payload: { id, fileName, totalChunks, totalReceived }
    const key = payload.id;
    createReceiveCard(key, payload.file);
});

EventsOn("receiving-progress", (payload) => {
    const key = payload.id;

    const received = Number(payload.totalReceived);
    const total = Number(payload.totalBytes);

    console.log("Received " + received + " Total " + total)

    const progress = total > 0 ? (received / total) * 100 : 0;

    updateReceiveProgress(key, progress, `${formatBytes(received)} of ${formatBytes(total)}`);
});

// It is verified and has its real name.
EventsOn("file-received", (payload) => {
    const transfer = takeReceiving(payload.id);
    if (!transfer) return;
    markRowDone(transfer.el);
    setTimeout(() => removeRowAnimated(transfer.el), 2500);
});

EventsOn("receiving-failed", (payload) => {
    const transfer = takeReceiving(payload.id);
    if (transfer) endRow(transfer.el, payload);
    if (!payload.cancelled) showToast(`Couldn't receive "${payload.file}"`, payload.reason, "error");
});

// --- UI creators & helpers ---

function createReceiveCard(key, fileName) {
    if (receivingTransfers.has(key)) return;

    const card = createTransferRow(key, fileName, "receive");
    card.dataset.key = key;

    receivingTransfers.set(key, {
        el: card,
        lastProgress: 0
    });

    updateReceiveCount();
}

function updateReceiveProgress(key, progress, detail) {
    const transfer = receivingTransfers.get(key);
    if (!transfer) return;

    transfer.lastProgress = progress;
    setRowProgress(transfer.el, progress, detail);
}

function takeReceiving(key) {
    const transfer = receivingTransfers.get(key);
    receivingTransfers.delete(key);
    return transfer;
}

function updateReceiveCount() {
    refreshTransfersPanel();
}
