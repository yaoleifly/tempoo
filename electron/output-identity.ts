/**
 * Tells whether a tool's output is still the one last sent.
 *
 * Objects go by identity: a WeakMap hands out a number, so nothing is kept
 * alive. A string has no identity a WeakMap could hold, and treating it as
 * always new re-sent every string output of the bubble with every streamed
 * chunk: megabytes per token on a long Claude Code turn (#581). A string is
 * compared by value instead. The mark points at the string the live message
 * holds anyway, and `===` answers at once when it is that same string.
 */
export interface OutputMark {
    id: number;
    value?: unknown; // the output itself when it is not an object
}

const PRIMITIVE = -1;

export class OutputIdentity {
    private ids = new WeakMap<object, number>();
    private next = 1;

    mark(output: unknown): OutputMark {
        if (output == null) return { id: 0 };
        if (typeof output !== 'object') return { id: PRIMITIVE, value: output };
        let id = this.ids.get(output);
        if (id === undefined) {
            id = this.next++;
            this.ids.set(output, id);
        }
        return { id };
    }

    same(mark: OutputMark, output: unknown): boolean {
        if (output == null) return mark.id === 0;
        if (typeof output !== 'object') return mark.id === PRIMITIVE && Object.is(mark.value, output);
        return mark.id === this.ids.get(output);
    }
}
