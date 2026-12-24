export interface EmbeddingProviderInfo {
    name: string;
    type: string;
    model: string;
    dimensions: number;
    max_tokens: number;
    max_batch_size: number;
    status: string;
    api_url: string;
    rate_limit_per_minute: number;
    is_default: boolean;
    last_error?: string;
    success_count: number;
    error_count: number;
}
export interface EmbeddingMetadata {
    model: string;
    provider: string;
    dimensions: number;
    tokens: number;
    source?: string;
    language?: string;
    input_type?: string;
    cache_hit: boolean;
    processing_time: string;
}
export interface GenerateEmbeddingRequest {
    text: string;
    provider?: string;
    input_type?: string;
    metadata?: Record<string, string>;
    source?: string;
    language?: string;
    cache_bypass?: boolean;
}
export interface GenerateEmbeddingResponse {
    embedding: number[];
    timestamp: string;
    metadata?: EmbeddingMetadata;
}
export interface ListProvidersRequest {
    include_unavailable?: boolean;
}
export interface ListProvidersResponse {
    providers: EmbeddingProviderInfo[];
    default_provider: string;
    timestamp: string;
}
export interface SetProviderStatusResponse {
    name: string;
    enabled: boolean;
    timestamp: string;
}
export interface EmbeddingsClient {
    generate(req: GenerateEmbeddingRequest): Promise<GenerateEmbeddingResponse>;
    listProviders(req?: ListProvidersRequest): Promise<ListProvidersResponse>;
    setDefaultProvider(providerName: string): Promise<void>;
    setProviderStatus(name: string, enabled: boolean): Promise<SetProviderStatusResponse>;
    getCacheStats(): Promise<EmbeddingCacheStats>;
    clearCache(req?: ClearEmbeddingCacheRequest): Promise<ClearEmbeddingCacheResponse>;
    getProvider(name: string): Promise<EmbeddingProviderDetails>;
}
export interface EmbeddingCacheStats {
    enabled: boolean;
    size: number;
    capacity: number;
    hits: number;
    misses: number;
    hit_rate: number;
    evictions: number;
    memory_bytes?: number;
    compression_enabled: boolean;
    compression_ratio?: number;
    timestamp: string;
}
export interface ClearEmbeddingCacheRequest {
    provider?: string;
    all?: boolean;
}
export interface ClearEmbeddingCacheResponse {
    entries_cleared: number;
    provider?: string;
    timestamp: string;
}
export interface EmbeddingProviderDetails extends EmbeddingProviderInfo {
    timeout: string;
    avg_latency: string;
    last_error_time?: string;
    timestamp: string;
}
//# sourceMappingURL=embedding_sdk.d.ts.map