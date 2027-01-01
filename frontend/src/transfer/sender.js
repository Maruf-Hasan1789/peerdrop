import {EventsOn} from "../../wailsjs/runtime";
import {DisconnectPeer, PickFiles, PickFolder, SendFileToPeer} from "../../wailsjs/go/app/App";
import {escapeHtml, fileTypeOf, showToast} from "../utils/utils";
import {closeModal, onModalDismiss, openModal} from "../core/modal";
import {
    createTransferRow, createWaitingRow, dropRow, endRow, markRowDone, markRowFailed, removeRowAnimated, setRowProgress,
} from "./transfersPanel";

const connectionErrorMsg = document.getElementById('connection-error-msg');
const ERROR_MODAL_ID = 'connection-error-modal';
const closeErrorBtn = document.getElementById('close-error');
const sendFileButton = document.getElementById("send-btn");
export const receiverSelect = document.getElementById("receiver-select");
const clearSelection = document.getElementById("clear-selection");



const fileInfoBar = document.getElementById("file-info-bar");
const dropZone = document.getElementById("drop-zone");
const clearFileBtn = document.getElementById("clear-file");
let filePath = new Set();
const selectedFileList = document.getElementById("selectedFileListContainer");


const pickFile = document.getElementById("pick-file");
const pickFolder = document.getElementById("pick-folder");

const toggle = document.getElementById('browse-dropdown-toggle');
const menu = document.getElementById('browse-dropdown-menu');


const ongoingTransfers = new Map();
// item id -> card

function takeTransfer(id) {
    const card = ongoingTransfers.get(id);
    ongoingTransfers.delete(id);
    return card;
}

function initSendButton() {
    const btn = document.getElementById("send-btn");
    if (!btn) return;
    btn.addEventListener("click", async (event) => {
        event.preventDefault();
        event.stopPropagation();
        try {
            if (receiverSelect.value === "") {
                showToast("Choose a device first", "Pick who to send to from Nearby devices.", "info");
                return;
            }
            if (filePath.size === 0) {
                showToast("No files selected", "Drop files here or select Choose files.", "info");
                return;
            }

            const receiverId = receiverSelect.value;
            const paths = Array.from(filePath).filter(p => typeof p === "string" && p.trim().length > 0);
            if (paths.length === 0) {
                showToast("Couldn't read those files", "Try selecting them again.", "error");
                return;
            }

            // Cleared right away, so that another click can't send them twice.
            resetFileSelection();
            await offerFiles(receiverId, document.getElementById("selected-peer-name").textContent, paths);
        } catch (err) {
            console.error("Error while sending file:", err);
        }
    });
}

// Offers without an answer: {peerId, rows: path -> row, withdrawn}
const waitingOffers = new Set();

/** Offers files and shows them as waiting until the other user answers. */
async function offerFiles(peerId, peerName, paths) {
    const isWaiting = path => [...waitingOffers].some(o => o.peerId === peerId && o.rows.has(path));
    const fresh = paths.filter(path => !isWaiting(path));
    if (fresh.length === 0) {
        showToast("Already waiting", `${peerName} hasn't answered yet.`, "info");
        return;
    }

    removeFailedRows(peerId, fresh);
    const offer = {peerId, rows: new Map(), withdrawn: false};
    fresh.forEach(path => offer.rows.set(path, createWaitingRow(getFileName(path), peerName)));
    waitingOffers.add(offer);

    const retry = path => () => offerFiles(peerId, peerName, [path]);
    const fail = (label, reason) => offer.rows.forEach((row, path) => {
        row.dataset.path = path;
        row.dataset.peerId = peerId;
        markRowFailed(row, reason, {label, onRetry: retry(path)});
    });
    try {
        const answer = await SendFileToPeer(peerId, fresh);
        if (answer === "declined") fail("Declined", `${peerName} didn't accept it`);
        else if (answer === "unanswered") fail("No answer", `${peerName} didn't answer in time`);
        else offer.rows.forEach(dropRow); // items left out of a partial answer
    } catch (err) {
        if (offer.withdrawn) {
            offer.rows.forEach(dropRow);
            return;
        }
        const message = String(err?.message ?? err);
        fail("Failed", message);
        showConnectionError(message, () => offerFiles(peerId, peerName, fresh));
    } finally {
        waitingOffers.delete(offer);
    }
}

/** A failed attempt at the same thing is history once it is tried again. */
function removeFailedRows(peerId, paths) {
    document.querySelectorAll("#failed-list .transfer-row").forEach(row => {
        if (paths.includes(row.dataset.path) && row.dataset.peerId === peerId) removeRowAnimated(row);
    });
}

if (document.readyState === "loading") {
    document.addEventListener("DOMContentLoaded", initSendButton);
} else {
    initSendButton();
}


EventsOn("transfer-start", ({id, peerId, path, fileName}) => {
    const card = createTransferRow(id, fileName, "send");
    for (const offer of waitingOffers) {
        const waiting = offer.peerId === peerId && offer.rows.get(path);
        if (!waiting) continue;
        offer.rows.delete(path);
        dropRow(waiting);
    }
    card.dataset.path = path;
    card.dataset.peerId = peerId;
    ongoingTransfers.set(id, card);
});

EventsOn("transfer-progress", (payload) => {
    setRowProgress(ongoingTransfers.get(payload.id), Number(payload.sent), Number(payload.total));
});

// The other device has verified and saved it.
EventsOn("transfer-complete", (payload) => {
    const card = takeTransfer(payload.id);
    if (!card) return;
    markRowDone(card);
    setTimeout(() => removeRowAnimated(card), 2500);
});

EventsOn("transfer-failed", (payload) => {
    const card = takeTransfer(payload.id);
    if (card) endRow(card, payload, () => offerFiles(payload.peerId, payload.peer, [card.dataset.path]));
    if (!payload.cancelled) showToast(`Couldn't send "${payload.file}"`, payload.reason, "error");
});

EventsOn("wails:drop", (x, y, paths) => {
    console.log("DROP EVENT FIRED");
    console.log("Dropped files at: ", x, y);
    console.log("File paths: ", paths)

    if (paths && paths.length > 0) {
        console.log("File received via Drag & Drop");
        handleFileSelection(paths);
    }
})


document.addEventListener("dragover", (event) => event.preventDefault());


let tryAgain = null;

function showConnectionError(message, onTryAgain) {
    tryAgain = onTryAgain;
    connectionErrorMsg.textContent = message;
    openModal(ERROR_MODAL_ID, {focus: "#retry-send"});
}

function dismissConnectionError() {
    closeModal(ERROR_MODAL_ID);
}

closeErrorBtn.addEventListener('click', dismissConnectionError);
onModalDismiss(ERROR_MODAL_ID, dismissConnectionError);

document.getElementById('retry-send').addEventListener('click', () => {
    dismissConnectionError();
    tryAgain?.();
});


function getParentDir(path) {
    const i = Math.max(path.lastIndexOf("/"), path.lastIndexOf("\\"));
    return i > 0 ? path.slice(0, i) : path;
}

function getFileName(path) {
    console.log("Path : ", path)
    return path.split(/[/\\]/).pop();
}

export function handleFileSelection(paths) {
    // A cancelled picker returns nothing: keep the current selection.
    if (!paths || paths.length === 0) return;

    paths.forEach(path => filePath.add(path));

    renderSelectedFiles(filePath);
}

function renderSelectedFiles(filePath) {
    selectedFileList.innerHTML = "";

    for (const file of filePath) {
        const name = getFileName(file);
        const type = fileTypeOf(name);
        const div = document.createElement("div");
        div.classList.add("file-item");

        div.innerHTML = `<div class="file-thumb tone-${type.tone}" aria-hidden="true">
                            <svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#${type.icon}"></use></svg>
                        </div>
                        <div class="file-item-text">
                            <span class="file-name" title="${escapeHtml(file)}">${escapeHtml(name)}</span>
                            <span class="file-path">${escapeHtml(getParentDir(file))}</span>
                        </div>
                        <button type="button" class="remove-btn" aria-label="Remove ${escapeHtml(name)}" title="Remove">
                            <svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#close"></use></svg>
                        </button>`;

        div.querySelector(".remove-btn").addEventListener("click", (e) => {
            e.stopPropagation();
            const index = [...filePath].indexOf(file);
            filePath.delete(file);
            renderSelectedFiles(filePath);
            const remaining = selectedFileList.querySelectorAll(".remove-btn");
            (remaining[Math.min(index, remaining.length - 1)] || pickFile).focus();
        });

        selectedFileList.appendChild(div);
    }
    updateSendSummary();
}

export function updateSendSummary() {
    const n = filePath.size;
    const noun = n === 1 ? "item" : "items";
    const summary = document.getElementById("selected-file-summary");
    const label = document.getElementById("send-btn-label");
    if (summary) summary.textContent = `${n} ${noun} ready to send`;
    if (label) label.textContent = n > 0 ? `Send ${n} ${noun}` : "Send";
    sendFileButton.disabled = n === 0 || !receiverSelect.value;
    fileInfoBar.style.display = n ? "flex" : "none";
    document.querySelector(".composer").classList.toggle("has-files", n > 0);
    const guidance = document.getElementById("send-guidance");
    guidance.hidden = !!receiverSelect.value;
    guidance.textContent = "Choose a nearby device to send these files.";
}

function resetFileSelection() {
    const restoreFocus = fileInfoBar.contains(document.activeElement);
    filePath.clear();
    selectedFileList.innerHTML = "";
    updateSendSummary();
    if (restoreFocus) pickFile.focus();
    console.log("File Path: ", filePath);
}

if (clearFileBtn) {
    clearFileBtn.addEventListener("click", () => {
        resetFileSelection();
    });
}

clearSelection.addEventListener("click", () => {
    // This ends the connection, which also takes back unanswered offers.
    for (const offer of waitingOffers) {
        if (offer.peerId === receiverSelect.value) offer.withdrawn = true;
    }
    clearReceiverSelection();
});

export function clearReceiverSelection() {
    const restoreFocus = document.activeElement === clearSelection;
    if (receiverSelect.value.length > 0) {
        DisconnectPeer(receiverSelect.value).then(() => {
            console.log("Receiver Select is disconnected");
        });
    }

    console.log("Receiver Select Value: ", receiverSelect.value);

    document.getElementById("receiver-select").value = "";

    document.getElementById("selected-peer-name").textContent = "Choose a nearby device";
    const status = document.getElementById("selected-peer-status");
    status.textContent = "Select a device from the list to send files.";
    status.classList.remove("is-trusted", "is-warning");
    document.getElementById("pair-btn").hidden = true;
    const avatar = document.getElementById("selected-peer-avatar");
    if (avatar) {
        avatar.removeAttribute("style");
        avatar.innerHTML = `<svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#devices"></use></svg>`;
    }
    const card = document.getElementById("selected-peer-card");
    card.classList.remove("active");
    card.classList.add("empty-state");
    clearSelection.style.display = "none";

    document.querySelectorAll("#peer-list li").forEach(el => {
        el.classList.remove("selected");
        el.querySelector("button").setAttribute("aria-pressed", "false");
    });
    updateSendSummary();
    if (restoreFocus) (document.querySelector(".peer-button") || pickFile).focus();
}


pickFile.addEventListener("click", async () => {
    try {
        handleFileSelection(await PickFiles());
    } catch (err) {
        if (String(err).toLowerCase().includes("no file selected")) return;
        showToast("Couldn't choose files", "Please try choosing them again.", "error");
    }
});

pickFolder.addEventListener("click", async ()=> {
    setBrowseMenu(false, true);
    try {
        handleFileSelection(await PickFolder());
    } catch (err) {
        if (String(err).toLowerCase().includes("no folders selected")) return;
        showToast("Couldn't choose a folder", "Please try choosing it again.", "error");
    }
});

function setBrowseMenu(open, focus = false) {
    menu.style.display = open ? 'flex' : 'none';
    toggle.classList.toggle('is-open', open);
    toggle.setAttribute("aria-expanded", String(open));
    if (focus) (open ? pickFolder : toggle).focus();
}

toggle.addEventListener('click', (e) => {
    e.stopPropagation();
    setBrowseMenu(toggle.getAttribute("aria-expanded") !== "true");
});
toggle.addEventListener("keydown", e => {
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
        e.preventDefault();
        setBrowseMenu(true, true);
    }
});
menu.addEventListener("keydown", e => {
    if (e.key === "Escape") {
        e.preventDefault();
        e.stopPropagation();
        setBrowseMenu(false, true);
    }
    if (e.key === "Tab") setBrowseMenu(false, true);
});

document.addEventListener("keydown", e => {
    if (e.key === "Escape" && toggle.getAttribute("aria-expanded") === "true") {
        e.preventDefault();
        setBrowseMenu(false, true);
    }
});

// Hide dropdown if clicking outside
document.addEventListener('click', () => {
    setBrowseMenu(false);
});

dropZone.addEventListener("dragenter", () => dropZone.classList.add("drag-over"));
dropZone.addEventListener("dragleave", e => {
    if (!dropZone.contains(e.relatedTarget)) dropZone.classList.remove("drag-over");
});
document.addEventListener("drop", () => dropZone.classList.remove("drag-over"));

EventsOn("peer-incompatible", ({message}) => {
    showToast("A device couldn't send you files", message, "error");
});

EventsOn("transfer-unanswered", () => {
    showToast("No answer", "Nobody accepted the files on the other device. Try sending them again.", "error");
});

EventsOn("transfer-permission-denied", () => {
    showToast("Transfer declined", "The receiving device didn't accept the files.", "error");
});
