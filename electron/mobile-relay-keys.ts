// Each relay has its own key (Discord: ianjoyce_). `mobileRelay.registrationKey`
// is the key of the relay in use. When Remote Access moves to another relay,
// that key is put away in `mobileRelay.registrationKeys` under the address it
// belongs to, and the new relay gets the key it was given before, if any.
// Without this a self-hosted relay's key went to relay.alma.now, which
// refused it (4401), and typing one threw the Alma account's token away.
//
// Twin of server-go/internal/mobilerelay/relaykeys.go.

export interface RelayKeysForMove {
    registrationKey?: string;
    registrationKeys?: Record<string, string>;
}

/** The email an Alma account token names, or null for any other key. */
export function relayTokenEmail(key: string | undefined): string | null {
    if (!key) return null;
    try {
        const payload = JSON.parse(Buffer.from(key.split('.')[1], 'base64url').toString());
        return typeof payload?.email === 'string' ? payload.email : null;
    } catch {
        return null; // an opaque key
    }
}

export function relayKeysForMove(input: {
    from: string;
    to: string;
    current?: string;
    /** A key that came with the move ('' clears it). */
    given?: string;
    /** `mobileRelay.registrationKeys` as stored. */
    stored: unknown;
    defaultUrl: string;
    legacyUrl: string;
}): RelayKeysForMove {
    const address = (url: string) => {
        const u = url.replace(/\/+$/, '');
        return u === '' || u === input.legacyUrl ? input.defaultUrl : u;
    };
    const away = new Map<string, string>();
    if (input.stored && typeof input.stored === 'object' && !Array.isArray(input.stored)) {
        for (const [url, key] of Object.entries(input.stored)) {
            if (typeof key === 'string' && key) away.set(url, key);
        }
    }
    const from = address(input.from);
    const to = address(input.to);
    let key = input.current || undefined;
    if (from !== to) {
        key = away.get(to);
        if (input.current) {
            if (!key && to === input.defaultUrl && relayTokenEmail(input.current)) {
                // Stored before keys were kept apart: the Alma account's token
                // went along to the self-hosted relay. It is ours.
                key = input.current;
                away.delete(from);
            } else {
                away.set(from, input.current);
            }
        }
    }
    away.delete(to);
    if (input.given !== undefined) key = input.given || undefined;
    return { registrationKey: key, registrationKeys: away.size ? Object.fromEntries(away) : undefined };
}
