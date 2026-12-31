export const LAST_TAB_KEY = 'tsflow-last-tab';

export const KNOWN_TABS = ['/', '/me', '/analytics', '/policy'] as const;

export function showMeTab(login: string | null | undefined): boolean {
	return !!login?.trim();
}

// landingTarget is where a visit to the traffic page should go.
// No login keeps today's traffic page. A query string is a deep link and stays.
// A remembered tab wins. Otherwise a known login opens Me.
export function landingTarget(input: {
	login: string | null | undefined;
	pathname: string;
	search: string;
	stored: string | null;
}): string | null {
	if (!showMeTab(input.login)) return null;
	if (input.pathname !== '/') return null;
	if (input.search && input.search !== '?') return null;
	const stored = input.stored?.trim() ?? '';
	if (stored === '/') return null;
	if ((KNOWN_TABS as readonly string[]).includes(stored)) return stored;
	return '/me';
}

// resolveLanding applies landingTarget, then checks the default choice. With
// no remembered tab, a viewer who owns no devices stays on Traffic instead of
// opening an empty Me page. ownsDevices returns null when it can't tell, and
// that keeps Me.
export async function resolveLanding(
	input: Parameters<typeof landingTarget>[0],
	ownsDevices: () => Promise<boolean | null>
): Promise<string | null> {
	const target = landingTarget(input);
	if (target !== '/me' || input.stored?.trim() === '/me') return target;
	return (await ownsDevices()) === false ? null : target;
}

// meAccess is what the Me page should do. Before whoami answers it waits.
// Without a login there is no Me tab, so the page sends the viewer to Traffic.
export function meAccess(ready: boolean, login: string | null | undefined): 'wait' | 'redirect' | 'show' {
	if (!ready) return 'wait';
	return showMeTab(login) ? 'show' : 'redirect';
}

export function readLastTab(): string | null {
	if (typeof localStorage === 'undefined') return null;
	return localStorage.getItem(LAST_TAB_KEY);
}

export function rememberTab(pathname: string): void {
	if (typeof localStorage === 'undefined') return;
	if (!(KNOWN_TABS as readonly string[]).includes(pathname)) return;
	localStorage.setItem(LAST_TAB_KEY, pathname);
}
