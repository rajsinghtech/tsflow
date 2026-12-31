import { describe, expect, it } from 'vitest';
import { KNOWN_TABS, landingTarget, meAccess, resolveLanding, showMeTab } from './landing';

describe('Me tab landing', () => {
	it('hides Me and stays on Traffic when identity is unknown', () => {
		expect(showMeTab(undefined)).toBe(false);
		expect(showMeTab('')).toBe(false);
		expect(showMeTab('   ')).toBe(false);
		expect(
			landingTarget({ login: null, pathname: '/', search: '', stored: '/me' })
		).toBeNull();
		expect(
			landingTarget({ login: '', pathname: '/', search: '', stored: null })
		).toBeNull();
	});

	it('opens Me by default, keeps deep links, and honors the last tab', () => {
		expect(showMeTab('ada@example.com')).toBe(true);
		expect(
			landingTarget({ login: 'ada@example.com', pathname: '/', search: '', stored: null })
		).toBe('/me');
		expect(
			landingTarget({ login: 'ada@example.com', pathname: '/analytics', search: '', stored: null })
		).toBeNull();
		expect(
			landingTarget({ login: 'ada@example.com', pathname: '/', search: '?tailnet=alpha', stored: null })
		).toBeNull();
		expect(
			landingTarget({ login: 'ada@example.com', pathname: '/', search: '', stored: '/' })
		).toBeNull();
		expect(
			landingTarget({ login: 'ada@example.com', pathname: '/', search: '', stored: '/analytics' })
		).toBe('/analytics');
		expect(
			landingTarget({ login: 'ada@example.com', pathname: '/', search: '', stored: '/nope' })
		).toBe('/me');
	});

	it('treats a remembered New tab as no choice, now that the tab is gone', () => {
		expect(KNOWN_TABS).not.toContain('/new');
		expect(
			landingTarget({ login: 'ada@example.com', pathname: '/', search: '', stored: '/new' })
		).toBe('/me');
		expect(landingTarget({ login: null, pathname: '/', search: '', stored: '/new' })).toBeNull();
	});

	it('keeps the Me page waiting for whoami, then shows it or sends the viewer to Traffic', () => {
		expect(meAccess(false, undefined)).toBe('wait');
		expect(meAccess(false, 'ada@example.com')).toBe('wait');
		expect(meAccess(true, 'ada@example.com')).toBe('show');
		expect(meAccess(true, null)).toBe('redirect');
		expect(meAccess(true, '  ')).toBe('redirect');
	});
});

describe('old New tab links', () => {
	async function target(href: string): Promise<{ status: number; location: string }> {
		const { load } = await import('../../routes/new/+page');
		try {
			await load({ url: new URL(href) } as Parameters<typeof load>[0]);
		} catch (err) {
			return err as { status: number; location: string };
		}
		throw new Error('expected a redirect');
	}

	it('sends /new to Analytics and keeps the query string', async () => {
		expect(await target('http://tsflow.test/new?tailnet=lab&start=1&end=2')).toMatchObject({
			status: 307,
			location: '/analytics?tailnet=lab&start=1&end=2'
		});
		expect(await target('http://tsflow.test/new')).toMatchObject({ location: '/analytics' });
	});
});

describe('first visit landing', () => {
	const first = { login: 'ada@example.com', pathname: '/', search: '', stored: null };

	it('stays on Traffic when the viewer owns no devices', async () => {
		expect(await resolveLanding(first, async () => false)).toBeNull();
		expect(await resolveLanding({ ...first, stored: '/new' }, async () => false)).toBeNull();
	});

	it('opens Me when the viewer owns devices or the lookup failed', async () => {
		expect(await resolveLanding(first, async () => true)).toBe('/me');
		expect(await resolveLanding(first, async () => null)).toBe('/me');
	});

	it('skips the lookup for a remembered tab, a deep link, or no login', async () => {
		const never = async () => {
			throw new Error('unexpected lookup');
		};
		expect(await resolveLanding({ ...first, stored: '/me' }, never)).toBe('/me');
		expect(await resolveLanding({ ...first, stored: '/analytics' }, never)).toBe('/analytics');
		expect(await resolveLanding({ ...first, search: '?tailnet=lab' }, never)).toBeNull();
		expect(await resolveLanding({ ...first, login: null }, never)).toBeNull();
	});
});
