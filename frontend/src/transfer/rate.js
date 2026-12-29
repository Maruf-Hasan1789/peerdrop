import {formatBytes} from "../utils/format.js";

const WINDOW_MS = 5000; // the speed is an average over this long
const MIN_SPAN_MS = 900; // less than this says little
const STALLED_MS = 3000; // on a slow network, short gaps are normal

/**
 * Measures the speed of one transfer. The first sample is only the starting
 * point, so that data kept from an interrupted transfer does not count.
 */
export class RateMeter {
    #samples = [];

    add(bytes, now) {
        this.#samples.push({bytes, now});
    }

    /** Bytes per second, or null if it is too early to tell. */
    rate(now) {
        const s = this.#samples;
        // Keep one sample from before the window: it covers the start of it.
        while (s.length > 1 && now - s[1].now >= WINDOW_MS) s.shift();
        if (s.length === 0 || now - s[0].now < MIN_SPAN_MS) return null;
        const last = s[s.length - 1];
        const rate = (last.bytes - s[0].bytes) * 1000 / (now - s[0].now);
        return rate === 0 && now - last.now < STALLED_MS ? null : rate;
    }
}

export function formatTimeLeft(seconds) {
    if (seconds < 5) return "a few seconds left";
    if (seconds <= 55) return `${Math.ceil(seconds / 5) * 5} s left`;
    const minutes = Math.round(seconds / 60);
    if (minutes < 60) return `${minutes} min left`;
    if (minutes < 24 * 60) {
        const rest = minutes % 60;
        return `${Math.floor(minutes / 60)} h${rest ? ` ${rest} min` : ""} left`;
    }
    return "more than a day left";
}

/** For example "312 MB of 1.2 GB · 24 MB/s · 40 s left". */
export function describeProgress(done, total, rate) {
    const parts = [`${formatBytes(done)} of ${formatBytes(total)}`];
    if (done < total && rate !== null) {
        if (rate < 1) {
            parts.push("waiting…"); // nothing arrived for a while
        } else {
            parts.push(`${formatBytes(rate)}/s`, formatTimeLeft((total - done) / rate));
        }
    }
    return parts.join(" · ");
}
