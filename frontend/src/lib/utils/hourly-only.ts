// With tiered retention the server keeps only hourly totals before
// dataRange.hourlyUntil, and widens windows that reach into that span to
// whole hours.

const HOUR_MS = 60 * 60 * 1000;

export interface HourlyOnly {
	until: string;
	requestedStart: string;
	requestedEnd: string;
	start: string;
	end: string;
	note: string;
}

export interface HourlyWindow {
	until: number;
	start: number;
	end: number;
}

export function hourlyUntilMs(range: { hourlyUntil?: string } | null | undefined): number | null {
	const until = range?.hourlyUntil ? Date.parse(range.hourlyUntil) : NaN;
	return Number.isFinite(until) ? until : null;
}

// The window the server reads for [start, end), or null when minute data
// covers it.
export function hourlyWindow(start: number, end: number, until: number | null, dataStart = -Infinity): HourlyWindow | null {
	if (until === null || !(end > start) || start >= until || end <= dataStart) return null;
	return {
		until,
		start: Math.floor(start / HOUR_MS) * HOUR_MS,
		end: end < until ? Math.ceil(end / HOUR_MS) * HOUR_MS : end
	};
}

// The window a response covers, when the server widened it.
export function servedWindow(start: Date, end: Date, only: HourlyOnly | null | undefined): { start: Date; end: Date } {
	return only ? { start: new Date(only.start), end: new Date(only.end) } : { start, end };
}

// Moves inner boundaries of consecutive request windows onto whole hours
// inside the hourly span, so widening them does not count an hour twice.
export function alignToHours(windows: { start: number; end: number }[], until: number | null): { start: number; end: number }[] {
	if (until === null || windows.length < 2) return windows;
	const out: { start: number; end: number }[] = [];
	let start = windows[0].start;
	windows.forEach((window, index) => {
		let end = window.end;
		if (index < windows.length - 1 && end < until) end = Math.ceil(end / HOUR_MS) * HOUR_MS;
		if (end > start) {
			out.push({ start, end });
			start = end;
		}
	});
	return out;
}
