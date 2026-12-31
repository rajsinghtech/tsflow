// What Escape does in the search box: clear the text first, then leave the box.
export function searchEscape(value: string): 'clear' | 'blur' {
	return value ? 'clear' : 'blur';
}

export function focusesSearch(event: { key: string; metaKey: boolean; ctrlKey: boolean; altKey: boolean }): boolean {
	return event.key === '/' && !event.metaKey && !event.ctrlKey && !event.altKey;
}
