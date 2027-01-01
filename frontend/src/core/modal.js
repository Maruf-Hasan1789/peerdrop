// Shared modal behaviour: open/close, Esc, click-outside and focus handling.
// Overlays marked `data-dismissible` close on Esc or a backdrop click;
// a module can intercept that with onModalDismiss (e.g. to revert edits).

const dismissHandlers = new Map();
const lastFocus = new Map();

function syncModalState() {
    const opened = [...document.querySelectorAll(".modal-overlay.is-open")];
    const top = opened.at(-1);
    document.querySelector(".app-shell").inert = !!top;
    document.querySelector(".skip-link").inert = !!top;
    document.documentElement.classList.toggle("modal-active", !!top);
    opened.forEach(el => { el.inert = el !== top; });
}

function overlay(id) {
    return typeof id === "string" ? document.getElementById(id) : id;
}

export function isModalOpen(id) {
    const el = overlay(id);
    return !!el && el.classList.contains("is-open");
}

export function openModal(id, {focus, returnFocus} = {}) {
    const el = overlay(id);
    if (!el || isModalOpen(el)) return;
    lastFocus.set(el.id, returnFocus || document.activeElement);
    el.style.display = "flex";
    el.classList.add("is-open");
    syncModalState();
    const target = focus
        ? el.querySelector(focus)
        : el.querySelector("[autofocus]") || el.querySelector(".modal");
    if (target) {
        if (target.classList.contains("modal")) target.tabIndex = -1;
        requestAnimationFrame(() => target.focus({preventScroll: true}));
    }
}

export function closeModal(id) {
    const el = overlay(id);
    if (!el || !isModalOpen(el)) return;
    el.classList.remove("is-open");
    el.style.display = "none";
    el.inert = false;
    syncModalState();
    const prev = lastFocus.get(el.id);
    if (prev && document.contains(prev)) prev.focus({preventScroll: true});
}

/** Register what happens when the user dismisses (Esc / backdrop) a modal. */
export function onModalDismiss(id, handler) {
    dismissHandlers.set(id, handler);
}

function requestDismiss(el) {
    if (!el.hasAttribute("data-dismissible")) return;
    const handler = dismissHandlers.get(el.id);
    if (handler) handler();
    else closeModal(el);
}

document.addEventListener("keydown", (e) => {
    const open = [...document.querySelectorAll(".modal-overlay.is-open")];
    const top = open[open.length - 1];
    if (!top) return;
    if (e.key === "Escape") {
        e.preventDefault();
        requestDismiss(top);
    }
    if (e.key === "Tab") {
        const controls = [...top.querySelectorAll('button, input, a[href], [tabindex="0"]')]
            .filter(el => !el.disabled && el.tabIndex >= 0 && el.getClientRects().length > 0);
        const first = controls[0];
        const last = controls.at(-1);
        if (!first) {
            e.preventDefault();
            return;
        }
        if (e.shiftKey && (document.activeElement === first || !controls.includes(document.activeElement))) {
            e.preventDefault();
            last.focus();
        } else if (!e.shiftKey && (document.activeElement === last || !controls.includes(document.activeElement))) {
            e.preventDefault();
            first.focus();
        }
    }
});

document.querySelectorAll(".modal-overlay").forEach(el => {
    // Only a press that starts and ends on the backdrop counts as "outside".
    let downOnBackdrop = false;
    el.addEventListener("mousedown", (e) => { downOnBackdrop = e.target === el; });
    el.addEventListener("click", (e) => {
        if (downOnBackdrop && e.target === el) requestDismiss(el);
        downOnBackdrop = false;
    });
});
