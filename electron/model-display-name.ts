/**
 * The name a model picker shows for a stored model.
 *
 * Magpie writes each model's name into Alma as its own label, "<name> · <source>"
 * ("DeepSeek V4 Pro · OpenCode Go", "Fast · routing group"). A routing group
 * that reached Alma with no name of its own came out as " · routing group", so
 * three different groups showed as three identical rows with nothing before the
 * dot (X: @Orz_C). A name that is blank, or only the " · <source>" half, gets the
 * model id in its place: the group's own id ("fast" of group/fast) before
 * "· routing group", the whole id otherwise.
 *
 * Mirrored by server-go/internal/providers/displayname.go and the clients'
 * ModelInfo parsers (iOS, Android, desktop-native api).
 */
export function modelDisplayName(name: unknown, id: string): string {
    const n = typeof name === 'string' ? name.trim() : '';
    if (!n) return shortModelName(id);
    if (!n.startsWith('·')) return shortModelName(n);
    const source = n.slice(1).trim();
    if (!source) return shortModelName(id);
    const slash = id.lastIndexOf('/');
    const base = source.toLowerCase() === 'routing group' && slash >= 0 && slash < id.length - 1 ? id.slice(slash + 1) : shortModelName(id);
    return `${base} · ${source}`;
}

/**
 * A name without its resource path. Fireworks lists its models as
 * "accounts/fireworks/models/<name>" and its routers as
 * "accounts/fireworks/routers/<name>", thirty characters that say nothing, so a
 * narrow row was cut before the part that tells two models apart (Discord: jjb).
 * A router says that it is one, as a model may have the same name; another
 * account's model keeps the account ("me/my-tune"). Any other name is returned
 * as it is.
 */
export function shortModelName(name: string): string {
    const m = /^accounts\/([^/]+)\/(models|routers)\/(.+)$/s.exec(name);
    if (!m) return name;
    const model = m[1] === 'fireworks' ? m[3] : `${m[1]}/${m[3]}`;
    return m[2] === 'routers' ? `${model} · router` : model;
}
