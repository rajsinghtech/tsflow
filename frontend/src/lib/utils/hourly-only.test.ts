import { describe, expect, it } from 'vitest';
import { alignToHours, hourlyUntilMs, hourlyWindow, servedWindow } from './hourly-only';

const H = 3600_000;

describe('hourly-only data', () => {
	it('reads the boundary', () => {
		expect(hourlyUntilMs({ hourlyUntil: '1970-01-01T02:00:00Z' })).toBe(2 * H);
		expect(hourlyUntilMs({})).toBeNull();
		expect(hourlyUntilMs(null)).toBeNull();
	});
	it('widens windows inside the hourly span', () => {
		expect(hourlyWindow(10.5 * H, 11.5 * H, 20 * H)).toEqual({ until: 20 * H, start: 10 * H, end: 12 * H });
		expect(hourlyWindow(10.5 * H, 25.5 * H, 20 * H)).toEqual({ until: 20 * H, start: 10 * H, end: 25.5 * H });
		expect(hourlyWindow(20 * H, 25 * H, 20 * H)).toBeNull();
		expect(hourlyWindow(1 * H, 2 * H, null)).toBeNull();
		expect(hourlyWindow(1 * H, 2 * H, 20 * H, 5 * H)).toBeNull();
	});
	it('uses the served window', () => {
		const a = new Date(0);
		const b = new Date(H);
		expect(servedWindow(a, b, undefined)).toEqual({ start: a, end: b });
		const only = { until: '', requestedStart: '', requestedEnd: '', start: new Date(H).toISOString(), end: new Date(3 * H).toISOString(), note: '' };
		expect(servedWindow(a, b, only).end.getTime()).toBe(3 * H);
	});
	it('aligns inner boundaries on whole hours', () => {
		const windows = [
			{ start: 0, end: 10.5 * H },
			{ start: 10.5 * H, end: 21.5 * H },
			{ start: 21.5 * H, end: 30 * H }
		];
		expect(alignToHours(windows, 15 * H)).toEqual([
			{ start: 0, end: 11 * H },
			{ start: 11 * H, end: 21.5 * H },
			{ start: 21.5 * H, end: 30 * H }
		]);
		expect(alignToHours(windows, null)).toBe(windows);
	});
});
