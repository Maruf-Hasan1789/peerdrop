import {CancelTransfer} from "../../wailsjs/go/app/App";
import {escapeHtml, fileTypeOf, formatBytes} from "../utils/utils";
import {savedButtonsHtml} from "./saved";
import {describeProgress, RateMeter} from "./rate";

const body = document.getElementById("transfers-body");
const sendList = document.getElementById("transfer-list");
const receiveList = document.getElementById("receive-list");
const failedList = document.getElementById("failed-list");
const emptyEl = document.getElementById("transfers-empty");
const emptyTitle = document.getElementById("transfers-empty-title");
const emptyHint = document.getElementById("transfers-empty-hint");
const allCount = document.getElementById("all-count");
const sendCount = document.getElementById("send-file-count");
const receiveCount = document.getElementById("receive-count");
const failedCount = document.getElementById("failed-count");
const cancelAllBtn = document.getElementById("cancel-all");
const clearDoneBtn = document.getElementById("clear-done");
const tabs = document.querySelectorAll(".transfers-panel .tab");

const EMPTY_COPY = {
    all: ["No transfers yet", "Files you send or receive will appear here."],
    send: ["Nothing sending", "Pick a device, add files and press Send."],
    receive: ["Nothing incoming", "Files other devices send you will show up here."],
    failed: ["No failed transfers", "Interrupted transfers will be listed here."],
};

const DIR_META = {
    send: {icon: "arrow_upward", label: "Sending"},
    receive: {icon: "arrow_downward", label: "Receiving"},
};

/**
 * Builds a transfer row. Keeps the `.transfer-card`, `.file-label`,
 * `.status-label` and `.progress-bar` hooks used by sender.js / receiver.js.
 */
export function createTransferRow(id, fileName, direction) {
    const type = fileTypeOf(fileName);
    const meta = DIR_META[direction];
    const row = document.createElement("div");
    row.className = "transfer-card transfer-row";
    row.dataset.dir = direction;
    row.innerHTML = `
        <div class="file-thumb tone-${type.tone}" aria-hidden="true">
            <svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#${type.icon}"></use></svg>
        </div>
        <div class="transfer-main">
            <div class="transfer-line">
                <span class="file-label" title="${escapeHtml(fileName)}">${escapeHtml(fileName)}</span>
                <span class="status-label">0%</span>
            </div>
            <div class="progress-container" role="progressbar" aria-label="${escapeHtml(fileName)}" aria-valuenow="0"><div class="progress-bar" style="width: 0"></div></div>
            <div class="transfer-sub">
                <span class="dir-tag dir-${direction}">
                    <svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#${meta.icon}"></use></svg>${meta.label}
                </span>
                <span class="transfer-detail"></span>
            </div>
        </div>
    `;
    if (id != null) {
        const cancel = rowButton("row-cancel", "close", `Cancel ${fileName}`);
        cancel.addEventListener("click", () => {
            // The row changes once the transfer has really stopped.
            cancel.disabled = true;
            row.querySelector(".status-label").textContent = "Cancelling…";
            CancelTransfer(id);
        });
        row.appendChild(cancel);
    }
    (direction === "send" ? sendList : receiveList).appendChild(row);
    refreshTransfersPanel();
    return row;
}

/** A row for an item the other user has not accepted yet. */
export function createWaitingRow(fileName, peerName) {
    const row = createTransferRow(null, fileName, "send");
    row.classList.add("is-waiting");
    row.querySelector(".status-label").textContent = "Pending";
    row.querySelector(".transfer-detail").textContent = `Waiting for ${peerName} to accept`;
    // Show it, whatever list is open.
    if (!["all", "send"].includes(body.dataset.filter)) document.querySelector('.transfers-panel .tab[data-filter="all"]').click();
    refreshTransfersPanel();
    return row;
}

/** Removes a waiting row at once: the real row takes its place. */
export function dropRow(row) {
    row.remove();
    refreshTransfersPanel();
}

function rowButton(className, icon, label) {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = `row-dismiss ${className}`;
    btn.title = label;
    btn.setAttribute("aria-label", label);
    btn.innerHTML = `<svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#${icon}"></use></svg>`;
    return btn;
}

// Rows with a running transfer -> {done, total, meter}
const running = new Map();

/** Updates bar, label and speed. At 100% the data is there, but not verified yet. */
export function setRowProgress(row, done, total) {
    if (!row) return;
    const progress = running.get(row) ?? {meter: new RateMeter()};
    progress.done = done;
    progress.total = total;
    progress.meter.add(done, performance.now());
    running.set(row, progress);
    if (row.querySelector(".row-cancel")?.disabled) return;
    const pct = total > 0 ? Math.max(0, Math.min(100, (done / total) * 100)) : 0;
    row.querySelector(".progress-bar").style.width = `${pct}%`;
    const status = pct >= 100 ? "Verifying…" : `${Math.floor(pct)}%`;
    row.querySelector(".status-label").textContent = status;
    const bar = row.querySelector(".progress-container");
    bar.setAttribute("aria-valuenow", Math.floor(pct));
    bar.setAttribute("aria-valuetext", status);
    showSpeed(row, progress);
}

function showSpeed(row, {done, total, meter}) {
    row.querySelector(".transfer-detail").textContent = describeProgress(done, total, meter.rate(performance.now()));
}

// No progress events arrive when a transfer stalls, so also look regularly.
setInterval(() => running.forEach((progress, row) => showSpeed(row, progress)), 1000);

/** Shows that the item is verified and saved on the receiving device. */
export function markRowDone(row) {
    if (!row) return;
    const total = running.get(row)?.total;
    running.delete(row);
    if (total) row.querySelector(".transfer-detail").textContent = formatBytes(total);
    row.querySelector(".row-cancel")?.remove();
    row.classList.add("is-done");
    row.querySelector(".dir-tag").lastChild.textContent = row.dataset.dir === "send" ? "Sent" : "Received";
    row.querySelector(".status-label").innerHTML =
        `<svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#check_circle"></use></svg>Done`;
    refreshTransfersPanel();
}

/** Keeps a received item listed, with buttons to open it, until dismissed. */
export function markRowSaved(row, {savedId, openable, file}) {
    if (!row) return;
    markRowDone(row);
    const label = row.querySelector(".file-label"); // it may have been numbered
    label.textContent = label.title = file;
    row.insertAdjacentHTML("beforeend", savedButtonsHtml(savedId, openable, file));
    const dismiss = rowButton("", "close", `Remove ${file} from this list`);
    dismiss.addEventListener("click", () => removeRowAnimated(row));
    row.appendChild(dismiss);
    refreshTransfersPanel();
}

/** Fades a finished row out, then removes it. */
export function removeRowAnimated(row, onRemoved) {
    if (!row) return;
    running.delete(row);
    if (row.contains(document.activeElement)) {
        const next = row.nextElementSibling || row.previousElementSibling;
        (next?.querySelector("button:enabled") || document.querySelector(".transfers-panel .tab.active")).focus();
    }
    row.inert = true;
    row.classList.add("is-leaving");
    setTimeout(() => {
        row.remove();
        onRemoved?.();
        refreshTransfersPanel();
    }, 260);
}

/**
 * Moves a row to the Failed list, where it can be dismissed. If onRetry is
 * given it can be tried again; it returns a promise.
 */
export function markRowFailed(row, reason, {cancelled = false, label = "Failed", onRetry} = {}) {
    if (!row) return;
    running.delete(row);
    row.classList.remove("is-waiting");
    row.querySelector(".row-cancel")?.remove();
    row.classList.add("is-failed");
    row.querySelector(".status-label").innerHTML = cancelled
        ? "Cancelled"
        : `<svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#error"></use></svg>${label}`;
    row.querySelector(".transfer-detail").textContent = reason || "";
    const name = row.querySelector(".file-label").textContent;
    row.querySelector(".dir-tag").lastChild.textContent = row.dataset.dir === "send" ? "Outgoing" : "Incoming";
    if (onRetry) {
        const retry = rowButton("row-retry", "refresh", `Send ${name} again`);
        retry.addEventListener("click", async () => {
            retry.disabled = true;
            row.querySelector(".transfer-detail").textContent = "Waiting for the other device…";
            await onRetry();
            retry.disabled = false;
            row.querySelector(".transfer-detail").textContent = reason || "";
        });
        row.appendChild(retry);
    }
    const dismiss = rowButton("", "close", `Dismiss ${name}`);
    dismiss.addEventListener("click", () => removeRowAnimated(row));
    row.appendChild(dismiss);
    failedList.appendChild(row);
    refreshTransfersPanel();
}

/** Ends a row after a failed event: gone if cancelled here, else in Failed. */
export function endRow(row, payload, onRetry) {
    if (payload.cancelled === "here") {
        removeRowAnimated(row);
    } else {
        markRowFailed(row, payload.reason, {cancelled: payload.cancelled === "there", onRetry});
    }
}

export function refreshTransfersPanel() {
    const nSend = sendList.querySelectorAll(".transfer-row").length;
    const nReceive = receiveList.querySelectorAll(".transfer-row").length;
    const nFailed = failedList.querySelectorAll(".transfer-row").length;

    sendCount.textContent = nSend;
    receiveCount.textContent = nReceive;
    failedCount.textContent = nFailed;
    allCount.textContent = nSend + nReceive + nFailed;
    for (const count of [sendCount, receiveCount, failedCount, allCount]) {
        count.hidden = count.textContent === "0";
    }
    failedCount.classList.toggle("has-items", nFailed > 0);
    const focused = document.activeElement;
    clearDoneBtn.hidden = receiveList.querySelectorAll(".is-done:not(.is-leaving)").length < 2;
    cancelAllBtn.hidden = body.querySelectorAll(".row-cancel").length < 2;

    if ((focused === clearDoneBtn || focused === cancelAllBtn) && focused.hidden) {
        document.querySelector(".transfers-panel .tab.active").focus();
    }
    const filter = body.dataset.filter;
    const visible = {
        all: nSend + nReceive + nFailed,
        send: nSend,
        receive: nReceive,
        failed: nFailed,
    }[filter];
    emptyEl.hidden = visible > 0;
    [emptyTitle.textContent, emptyHint.textContent] = EMPTY_COPY[filter];
}

clearDoneBtn.addEventListener("click", () => {
    receiveList.querySelectorAll(".is-done").forEach(row => removeRowAnimated(row));
    refreshTransfersPanel();
});

cancelAllBtn.addEventListener("click", () => {
    body.querySelectorAll(".row-cancel:not(:disabled)").forEach(btn => btn.click());
});

tabs.forEach(tab => {
    tab.id = `transfer-filter-${tab.dataset.filter}`;
    tab.setAttribute("aria-controls", body.id);
    tab.addEventListener("click", () => {
        body.setAttribute("aria-labelledby", tab.id);
        tabs.forEach(t => {
            t.classList.toggle("active", t === tab);
            t.setAttribute("aria-selected", String(t === tab));
        });
        body.dataset.filter = tab.dataset.filter;
        refreshTransfersPanel();
    });
});

refreshTransfersPanel();
