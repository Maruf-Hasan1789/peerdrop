import {escapeHtml, fileTypeOf} from "../utils/utils";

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
const tabs = document.querySelectorAll(".transfers-panel .tab");

const EMPTY_COPY = {
    all: ["No transfers yet", "Your active transfers will appear here."],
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
export function createTransferRow(fileName, direction) {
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
            <div class="progress-container" role="progressbar" aria-label="${escapeHtml(fileName)}" aria-valuemin="0" aria-valuemax="100" aria-valuenow="0"><div class="progress-bar" style="width: 0"></div></div>
            <div class="transfer-sub">
                <span class="dir-tag dir-${direction}">
                    <svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#${meta.icon}"></use></svg>${meta.label}
                </span>
                <span class="transfer-detail"></span>
            </div>
        </div>
    `;
    (direction === "send" ? sendList : receiveList).appendChild(row);
    refreshTransfersPanel();
    return row;
}

/** Updates bar + label; shows a "Done" state at 100%. */
export function setRowProgress(row, progress, detail) {
    if (!row) return;
    const pct = Number.isFinite(progress) ? Math.max(0, Math.min(100, progress)) : 0;
    row.querySelector(".progress-bar").style.width = `${pct}%`;
    row.querySelector(".progress-container").setAttribute("aria-valuenow", String(Math.floor(pct)));
    const label = row.querySelector(".status-label");
    if (pct >= 100) {
        row.classList.add("is-done");
        label.innerHTML = `<svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#check_circle"></use></svg>Done`;
        row.querySelector(".dir-tag").innerHTML = `<svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#${DIR_META[row.dataset.dir].icon}"></use></svg>${row.dataset.dir === "send" ? "Sent" : "Received"}`;
    } else {
        label.textContent = `${Math.floor(pct)}%`;
    }
    if (detail !== undefined) row.querySelector(".transfer-detail").textContent = detail;
}

/** Fades a finished row out, then removes it. */
export function removeRowAnimated(row, onRemoved) {
    if (!row) return;
    row.classList.add("is-leaving");
    setTimeout(() => {
        const restoreFocus = row.contains(document.activeElement);
        const next = row.nextElementSibling?.querySelector(".row-dismiss")
            || row.previousElementSibling?.querySelector(".row-dismiss")
            || document.querySelector('.transfers-panel [aria-selected="true"]');
        row.remove();
        if (restoreFocus) next?.focus();
        onRemoved?.();
        refreshTransfersPanel();
    }, 260);
}

/** Moves a row to the Failed list with a dismiss button. */
export function markRowFailed(row, reason) {
    if (!row) return;
    row.classList.remove("is-done");
    row.classList.add("is-failed");
    row.querySelector(".progress-container").setAttribute("aria-valuetext", reason ? `Failed: ${reason}` : "Failed");
    row.querySelector(".dir-tag").textContent = row.dataset.dir === "send" ? "Sending interrupted" : "Receiving interrupted";
    row.querySelector(".status-label").innerHTML =
        `<svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#error"></use></svg>Failed`;
    row.querySelector(".transfer-detail").textContent = reason || "";
    if (!row.querySelector(".row-dismiss")) {
        const btn = document.createElement("button");
        btn.type = "button";
        btn.className = "row-dismiss";
        btn.setAttribute("aria-label", "Dismiss");
        btn.innerHTML = `<svg class="pd-icon" aria-hidden="true"><use href="/icons/ui.svg#close"></use></svg>`;
        btn.addEventListener("click", () => removeRowAnimated(row));
        row.appendChild(btn);
    }
    failedList.appendChild(row);
    refreshTransfersPanel();
}

export function refreshTransfersPanel() {
    const nSend = sendList.querySelectorAll(".transfer-row").length;
    const nReceive = receiveList.querySelectorAll(".transfer-row").length;
    const nFailed = failedList.querySelectorAll(".transfer-row").length;

    sendCount.textContent = nSend;
    receiveCount.textContent = nReceive;
    failedCount.textContent = nFailed;
    allCount.textContent = nSend + nReceive + nFailed;
    [sendCount, receiveCount, failedCount, allCount].forEach(el => { el.hidden = Number(el.textContent) === 0; });
    failedCount.classList.toggle("has-items", nFailed > 0);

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

tabs.forEach(tab => {
    tab.id = `transfer-filter-${tab.dataset.filter}`;
    tab.setAttribute("aria-controls", "transfers-body");
    tab.addEventListener("click", () => {
        tabs.forEach(t => {
            t.classList.toggle("active", t === tab);
            t.setAttribute("aria-selected", String(t === tab));
        });
        body.dataset.filter = tab.dataset.filter;
        body.setAttribute("aria-labelledby", tab.id);
        body.removeAttribute("aria-label");
        refreshTransfersPanel();
    });
});

body.setAttribute("aria-labelledby", "transfer-filter-all");
refreshTransfersPanel();
