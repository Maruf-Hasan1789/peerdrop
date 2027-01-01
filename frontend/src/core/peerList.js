import {EventsOn} from "../../wailsjs/runtime";
import {ListPeers} from "../../wailsjs/go/app/App";
import {clearReceiverSelection, receiverSelect, updateSendSummary} from "../transfer/sender";
import {startPairing} from "./trust";
import {escapeHtml, initialsOf} from "../utils/utils";

const peerListEl = document.getElementById("peer-list");
const activePeerCount = document.getElementById("active-peer-count");
const peerListEmpty = document.getElementById("peer-list-empty");
const pairBtn = document.getElementById("pair-btn");
const refreshBtn = document.getElementById("refresh-connected-peer-btn");

EventsOn("peer-connected", (peer) => {
    console.log("Peer Added from frontend")
    peersMap.set(peer.id, peer);
    updatePeerListUI();
    if (receiverSelect.value === peer.id) renderSelectedPeer(peer); // it may have a new name
    console.log("Peer " + peer)
    console.log(`[CONNECTED] ${peer.user_name} (${peer.id}) : ${peer.port}`);
});

EventsOn("peer-disconnected", (peer) => {
    console.log(`[DISCONNECTED] ${peer.user_name} (${peer.id})`);

    // Running transfers report their own failures.
    peersMap.delete(peer.id);
    if (receiverSelect.value === peer.id) clearReceiverSelection();
    updatePeerListUI();
});

// Local Map to store peers
const peersMap = new Map();

// Fetch peers from backend
export async function fetchPeers() {
    refreshBtn.disabled = true;
    refreshBtn.classList.add("is-refreshing");
    peerListEl.setAttribute("aria-busy", "true");
    document.getElementById("discovery-title").textContent = "Looking for devices…";
    document.getElementById("discovery-hint").textContent = "Checking your local network.";
    try {
        const peers = await ListPeers();
        console.log("Peer From Backend " + peers)
        peersMap.clear();
        (peers || []).forEach(peer => peersMap.set(peer.id, peer));
        updatePeerListUI();
        const selected = peersMap.get(receiverSelect.value);
        if (selected) renderSelectedPeer(selected);
    } catch (err) {
        console.error("Failed to fetch peers:", err);
        document.getElementById("discovery-title").textContent = "Couldn't load devices";
        document.getElementById("discovery-hint").textContent = "Check your network connection, then refresh to try again.";
    } finally {
        refreshBtn.disabled = false;
        refreshBtn.classList.remove("is-refreshing");
        peerListEl.setAttribute("aria-busy", "false");
    }
}

EventsOn("trust-changed", fetchPeers);

/** What the user should know about a device, in a few words. */
function peerStatus(peer) {
    if (peer.compatible === false) return "Needs a PeerDrop update";
    if (peer.trusted) return "Trusted";
    if (peer.lookalike) return "Same name, not trusted";
    return "Not verified";
}

// Update the DOM

export function updatePeerListUI() {
    console.log("Updating Peer List...");

    // Clear the list and the dropdown
    const focusedPeer = document.activeElement.closest(".peer-item")?.dataset.peerId;
    peerListEl.innerHTML = '';

    peersMap.forEach(peer => {
        const li = document.createElement("li");
        li.classList.add("peer-item");
        li.dataset.peerId = peer.id;

        if (receiverSelect.value === peer.id) li.classList.add("selected");

        li.innerHTML = `
            <button type="button" class="peer-button" aria-pressed="${receiverSelect.value === peer.id}" title="Send to ${escapeHtml(peer.user_name || 'Peer')}">
            <span class="peer-avatar" aria-hidden="true">
                ${escapeHtml(initialsOf(peer.user_name || "Peer"))}
            </span>
            <span class="peer-info">
                <span class="peer-name">${escapeHtml(peer.user_name || 'Peer')}</span>
                <span class="peer-meta${peer.trusted ? " is-trusted" : peer.lookalike ? " is-warning" : ""}">${peerStatus(peer)}</span>
            </span>
            <svg class="peer-check pd-icon" aria-hidden="true"><use href="/icons/ui.svg#check_circle"></use></svg>
            </button>
        `;
        li.querySelector("button").addEventListener("click", () => {
            document.querySelectorAll("#peer-list li").forEach(el => {
                el.classList.remove("selected");
                el.querySelector("button").setAttribute("aria-pressed", "false");
            });
            li.classList.add("selected");
            li.querySelector("button").setAttribute("aria-pressed", "true");
            renderSelectedPeer(peer);
        });

        peerListEl.appendChild(li);
        if (focusedPeer === peer.id) li.querySelector("button").focus({preventScroll: true});
    });

    if (activePeerCount) activePeerCount.textContent = peersMap.size.toString();
    if (peerListEmpty) peerListEmpty.hidden = peersMap.size > 0;
    document.getElementById("discovery-title").textContent = "No devices found";
    document.getElementById("discovery-hint").textContent = "Open PeerDrop on another device connected to the same Wi-Fi or local network.";
}

function renderSelectedPeer(peer) {
    receiverSelect.value = peer.id;

    document.getElementById("selected-peer-name").textContent = peer.user_name || "Peer";
    const status = document.getElementById("selected-peer-status");
    status.textContent = peerStatus(peer);
    status.classList.toggle("is-trusted", !!peer.trusted);
    status.classList.toggle("is-warning", !!peer.lookalike);
    pairBtn.hidden = peer.trusted || peer.compatible === false;

    const avatar = document.getElementById("selected-peer-avatar");
    avatar.textContent = initialsOf(peer.user_name || "Peer");

    const card = document.getElementById("selected-peer-card")
    card.classList.remove("empty-state");
    card.classList.add("active");
    document.getElementById("clear-selection").style.display = "flex";
    updateSendSummary();
}

refreshBtn.addEventListener("click", fetchPeers);
pairBtn.addEventListener("click", async () => {
    pairBtn.disabled = true;
    await startPairing(receiverSelect.value);
    pairBtn.disabled = false;
});

updatePeerListUI();
fetchPeers();
