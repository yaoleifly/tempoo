import { tool, zodSchema } from 'ai';
import { z } from 'zod';
import { memoryService, formatMemoriesForContext, type EmbeddingProvider } from '../memory-service';
import { databaseService } from '../database-sqlite';
import { parseModelString } from '../model-utils';
import { getEmbeddingSdkType } from '../database-schema';
import { embedderOf } from '../magpie-embedders';

// Input schema for recall tool
const recallInputSchema = z.object({
    query: z.string().min(1).describe('The search query to find relevant memories'),
    limit: z.number().int().positive().max(20).optional().default(5).describe('Maximum number of memories to retrieve'),
    threshold: z.number().min(0).max(1).optional().default(0.3).describe('Minimum similarity threshold (0-1)'),
});

// Memory result schema
const memoryResultSchema = z.object({
    id: z.string(),
    content: z.string(),
    score: z.number(),
    createdAt: z.string(),
    metadata: z
        .object({
            source: z.string().optional(),
            tags: z.array(z.string()).optional(),
            importance: z.number().optional(),
            durability: z.string().optional(),
        })
        .optional(),
});

// Output schema for recall tool
const recallOutputSchema = z.object({
    query: z.string(),
    found: z.number(),
    memories: z.array(memoryResultSchema),
    formattedContext: z.string().optional(),
    error: z.string().optional(),
});

// Helper to validate URL
function isValidUrl(urlString: string | undefined): boolean {
    if (!urlString) return false;
    try {
        new URL(urlString);
        return true;
    } catch {
        return false;
    }
}

// Get embedding provider from settings and available providers
// This is extracted from APIServer.getEmbeddingProvider for reuse
export function getEmbeddingProvider(): EmbeddingProvider | null {
    const providers = databaseService.getAllProviders();

    // Get configured embedding model from settings
    const settingsResult = databaseService.getSettings();
    let configuredProviderId: string | undefined;
    let embeddingModel = 'text-embedding-3-small';

    if (settingsResult) {
        try {
            const parsed = JSON.parse(settingsResult.settingsData);
            if (parsed.memory?.embeddingModel) {
                const embeddingModelValue = parsed.memory.embeddingModel;
                const parsedEmbeddingModel = parseModelString(embeddingModelValue);
                if (parsedEmbeddingModel) {
                    configuredProviderId = parsedEmbeddingModel.providerId;
                    embeddingModel = parsedEmbeddingModel.modelId;
                } else {
                    embeddingModel = embeddingModelValue;
                }
            }
        } catch {
            // Ignore parse errors, use default
        }
    }

    // Local embedding model (built-in, no external provider needed)
    if (configuredProviderId === '__local__') {
        return {
            type: 'local',
            model: embeddingModel,
        };
    }

    // Helper: check if a provider has sufficient credentials for embedding
    // Local/custom providers with a baseURL don't need an API key (e.g., Ollama, LM Studio)
    const hasCredentials = (p: { apiKey: string; baseURL?: string | null; type: string }): boolean =>
        !!p.apiKey || (p.type === 'custom' && !!p.baseURL && isValidUrl(p.baseURL));

    // If a specific provider is configured, try to use it
    if (configuredProviderId) {
        const configuredProvider = providers.find(p => p.id === configuredProviderId && p.enabled && hasCredentials(p));
        if (configuredProvider) {
            const baseURL = configuredProvider.baseURL && isValidUrl(configuredProvider.baseURL) ? configuredProvider.baseURL : undefined;
            return {
                type: getEmbeddingSdkType(configuredProvider.type),
                apiKey: configuredProvider.apiKey || undefined,
                baseURL,
                model: embedderOf(configuredProvider.availableModels, embeddingModel),
            };
        }
    }

    // Fallback: Prefer OpenAI provider
    const openaiProvider = providers.find(p => p.type === 'openai' && p.enabled && p.apiKey);
    if (openaiProvider) {
        const baseURL = openaiProvider.baseURL && isValidUrl(openaiProvider.baseURL) ? openaiProvider.baseURL : undefined;
        return {
            type: 'openai',
            apiKey: openaiProvider.apiKey,
            baseURL,
            model: embedderOf(openaiProvider.availableModels, embeddingModel),
        };
    }

    // Try Google provider
    const googleProvider = providers.find(p => p.type === 'google' && p.enabled && p.apiKey);
    if (googleProvider) {
        // The provider's own endpoint (a proxy, a regional gateway), not always Google's default.
        const baseURL = googleProvider.baseURL && isValidUrl(googleProvider.baseURL) ? googleProvider.baseURL : undefined;
        return {
            type: 'google',
            apiKey: googleProvider.apiKey,
            baseURL,
            model: embeddingModel || 'text-embedding-004',
        };
    }

    // Fall back to custom provider if it has a valid baseURL (apiKey optional for local models)
    const customProvider = providers.find(p => p.type === 'custom' && p.enabled && hasCredentials(p) && p.baseURL && isValidUrl(p.baseURL));
    if (customProvider) {
        return {
            type: 'custom',
            apiKey: customProvider.apiKey || undefined,
            baseURL: customProvider.baseURL || undefined,
            model: embeddingModel,
        };
    }

    return null;
}

export const recallTool = tool({
    description: `Search and retrieve relevant memories from the memory store using semantic similarity.
Use this tool when you need to recall information from past conversations or stored knowledge that wasn't automatically retrieved.
This is useful when:
- The user asks about something discussed in previous conversations
- You need additional context that might be stored in memory
- The automatically retrieved memories don't cover what's needed
- You want to check if specific information has been remembered`,
    inputSchema: zodSchema(recallInputSchema),
    outputSchema: zodSchema(recallOutputSchema),
    execute: async ({ query, limit = 5, threshold = 0.3 }) => {
        // Check if memory service is ready
        if (!memoryService.isReady()) {
            const status = memoryService.getStatus();
            return {
                query,
                found: 0,
                memories: [],
                error: status.error || 'Memory service not available',
            };
        }

        // Get embedding provider
        const embeddingProvider = getEmbeddingProvider();
        if (!embeddingProvider) {
            return {
                query,
                found: 0,
                memories: [],
                error: 'No embedding provider available. Please configure an OpenAI, Google, or custom provider with API key.',
            };
        }

        try {
            // Generate embedding for the query
            const queryEmbedding = await memoryService.generateEmbedding(query, embeddingProvider);

            // Search memories
            const results = await memoryService.searchMemories(queryEmbedding, {
                limit,
                threshold,
            });

            // Format results
            const memories = results.map(m => ({
                id: m.id,
                content: m.content,
                score: m.score,
                createdAt: m.createdAt,
                metadata: m.metadata
                    ? {
                          source: m.metadata.source,
                          tags: m.metadata.tags,
                          importance: m.metadata.importance,
                          durability: m.metadata.durability,
                      }
                    : undefined,
            }));

            // Generate formatted context if memories found
            const formattedContext = results.length > 0 ? formatMemoriesForContext(results) : undefined;

            return {
                query,
                found: memories.length,
                memories,
                formattedContext,
            };
        } catch (error) {
            const errorMessage = error instanceof Error ? error.message : 'Unknown error occurred';
            console.error('[Recall] Error:', error);
            return {
                query,
                found: 0,
                memories: [],
                error: errorMessage,
            };
        }
    },
});
