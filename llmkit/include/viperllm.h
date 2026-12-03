// C API of libViperLLMBridge. UTF-8 strings; returned char* are freed with vlk_free.
// On failure a function returns NULL / NaN and sets *err (may be NULL) to a message to vlk_free.
// Calls block until done; call one at a time per process.
#ifndef VIPERLLM_H
#define VIPERLLM_H
void* vlk_gen_load(const char* dir, int maxTokens, char** err);
char* vlk_gen_chat(void* h, const char* system, const char* user, int maxTokens, int greedy, char** err);
char* vlk_gen_chat_json(void* h, const char* messagesJSON, int maxTokens, char** err);
void* vlk_rr_load(const char* dir, char** err);
double vlk_rr_score(void* h, const char* prompt, char** err);
void vlk_close(void* h);
void vlk_free(char* s);
#endif
