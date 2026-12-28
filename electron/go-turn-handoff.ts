/** A prepared turn must reach the current Go bridge, even when prepare outlives its socket. */
export interface GoTurnHandoff<T extends { readyState: number }> {
    source: T;
    current(): T | null;
    ownsTurn(): boolean;
    send(socket: T): boolean;
    fail(error: Error): Promise<void>;
}

export async function handoffGoTurn<T extends { readyState: number }>(handoff: GoTurnHandoff<T>): Promise<'sent' | 'superseded' | 'failed'> {
    if (!handoff.ownsTurn()) return 'superseded';
    try {
        const socket = handoff.source.readyState === 1 ? handoff.source : handoff.current();
        if (!socket || socket.readyState !== 1) throw new Error('The Go backend connection closed before the turn could start.');
        if (!handoff.send(socket)) throw new Error('The Go backend could not receive the prepared turn.');
        return 'sent';
    } catch (error) {
        // Do not replay a send whose delivery is uncertain: fail the owned turn visibly.
        await handoff.fail(error instanceof Error ? error : new Error(String(error)));
        return 'failed';
    }
}
