import { describe, expect, it } from 'vitest';
import { normalizeProviderCustomHeaders } from './providerCustomHeaders';

describe('normalizeProviderCustomHeaders', () => {
    it('stringifies an object sent through the API', () => {
        expect(normalizeProviderCustomHeaders({ 'x-opencode-session': 'abc' })).toBe('{"x-opencode-session":"abc"}');
        expect(normalizeProviderCustomHeaders({ 'x-a': '1', 'x-b': '2' })).toBe('{"x-a":"1","x-b":"2"}');
        expect(normalizeProviderCustomHeaders({})).toBe('{}');
        expect(normalizeProviderCustomHeaders(Object.assign(Object.create(null), { 'x-a': '1' }))).toBe('{"x-a":"1"}');
    });

    it('keeps a __proto__ header instead of dropping it', () => {
        const headers = JSON.parse('{"__proto__":"x"}');
        expect(normalizeProviderCustomHeaders(headers)).toBe('{"__proto__":"x"}');
    });

    it('passes the stored JSON string through unchanged', () => {
        expect(normalizeProviderCustomHeaders('{"x-a":"1"}')).toBe('{"x-a":"1"}');
        // Unparseable stored strings are tolerated by readers; keep them.
        expect(normalizeProviderCustomHeaders('{nope')).toBe('{nope');
    });

    it('maps null and undefined to null', () => {
        expect(normalizeProviderCustomHeaders(null)).toBeNull();
        expect(normalizeProviderCustomHeaders(undefined)).toBeNull();
    });

    it('rejects non-string header values and non-plain-object shapes clearly', () => {
        expect(() => normalizeProviderCustomHeaders({ 'x-a': 1 })).toThrow('customHeaders["x-a"] must be a string');
        expect(() => normalizeProviderCustomHeaders({ 'x-a': null })).toThrow('customHeaders["x-a"] must be a string');
        expect(() => normalizeProviderCustomHeaders({ 'x-a': { nested: '1' } })).toThrow(
            'customHeaders["x-a"] must be a string',
        );
        expect(() => normalizeProviderCustomHeaders(['x-a'])).toThrow(/must be a JSON string or an object/);
        expect(() => normalizeProviderCustomHeaders(42)).toThrow(/must be a JSON string or an object/);
        expect(() => normalizeProviderCustomHeaders(new Date())).toThrow(/must be a JSON string or an object/);
    });
});
