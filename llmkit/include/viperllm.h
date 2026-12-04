// C API of libViperLLMBridge. UTF-8 strings; returned char* are freed with vlk_free.
// On failure a function returns NULL / NaN and sets *err (may be NULL) to a message to vlk_free.
// Calls block until done; call one at a time per process.
#ifndef VIPERLLM_H
#define VIPERLLM_H
void* vlk_gen_load(const char* dir, int maxTokens, char** err);
char* vlk_gen_chat(void* h, const char* system, const char* user, int maxTokens, int greedy, char** err);
char* vlk_gen_chat_json(void* h, const char* messagesJSON, int maxTokens, char** err);
// With tool schemas (JSON array); returns {"text":...,"calls":[{"name":...,"arguments":{...}}]}.
char* vlk_gen_chat_tools(void* h, const char* messagesJSON, const char* toolsJSON, int maxTokens, char** err);
void* vlk_rr_load(const char* dir, char** err);
double vlk_rr_score(void* h, const char* prompt, char** err);
void vlk_close(void* h);
// Voice (Whisper large-v3 turbo, WhisperKit): load once; vlk_listen records one phrase from the microphone until
// silence (or vlk_listen_stop) and returns its text, "" if nothing was said, NULL + "cancelled" after vlk_listen_cancel.
void* vlk_whisper_load(const char* modelDir, const char* tokenizerDir, char** err);
void vlk_whisper_close(void* h);
char* vlk_listen(void* h, char** err);
void vlk_listen_stop(void);
void vlk_listen_cancel(void);
float vlk_mic_level(void);
void vlk_free(char* s);
#endif
