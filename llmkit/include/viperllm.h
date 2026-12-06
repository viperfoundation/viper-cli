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
// Voice messages: the text of an audio file (m4a, or the audio of an mp4; "" if silent), its length in seconds as
// Whisper gets it (-1 + err on failure), and a microphone recording to m4a (AAC 44.1 kHz mono 32 kbit/s, like the app):
// vlk_rec_start returns 0 / -1 + err, vlk_rec_stop closes the file and returns the seconds (-1: none running).
char* vlk_transcribe_file(void* h, const char* path, char** err);
double vlk_audio_seconds(const char* path, char** err);
int vlk_rec_start(const char* path, char** err);
double vlk_rec_stop(void);
float vlk_rec_level(void);
void vlk_free(char* s);
#endif
