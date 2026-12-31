import { writable } from 'svelte/store';

// True while the tailnet on screen is configured to collect no flow logs.
// Kept apart from the tailnet store so timeline components can read it alone.
export const flowsDisabled = writable(false);
