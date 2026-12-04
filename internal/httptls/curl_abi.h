// TinyGo's minimal C SDK omits system libcurl headers. These are the
// public POSIX libcurl ABI declarations used by the transport.
#include <stddef.h>

typedef struct Curl_easy CURL;
typedef struct Curl_multi CURLM;
typedef int CURLcode;
typedef int CURLMcode;
typedef int curl_socket_t;
struct curl_slist;
struct curl_waitfd;

typedef struct {
    int msg;
    CURL *easy_handle;
    union {
        void *whatever;
        CURLcode result;
    } data;
} CURLMsg;

CURLcode curl_global_init(long);
CURL *curl_easy_init(void);
void curl_easy_cleanup(CURL *);
CURLcode curl_easy_setopt(CURL *, int, ...);
CURLcode curl_easy_getinfo(CURL *, int, ...);
struct curl_slist *curl_slist_append(struct curl_slist *, const char *);
void curl_slist_free_all(struct curl_slist *);
CURLcode curl_easy_send(CURL *, const void *, size_t, size_t *);
CURLcode curl_easy_recv(CURL *, void *, size_t, size_t *);
const char *curl_easy_strerror(CURLcode);
CURLM *curl_multi_init(void);
CURLMcode curl_multi_cleanup(CURLM *);
CURLMcode curl_multi_add_handle(CURLM *, CURL *);
CURLMcode curl_multi_remove_handle(CURLM *, CURL *);
CURLMcode curl_multi_perform(CURLM *, int *);
CURLMcode curl_multi_wait(CURLM *, struct curl_waitfd *, unsigned int, int, int *);
CURLMsg *curl_multi_info_read(CURLM *, int *);
const char *curl_multi_strerror(CURLMcode);

enum {
    CURL_GLOBAL_DEFAULT = 3,
    CURLE_OK = 0,
    CURLE_COULDNT_CONNECT = 7,
    CURLE_OPERATION_TIMEDOUT = 28,
    CURLE_SSL_CONNECT_ERROR = 35,
    CURLE_SEND_ERROR = 55,
    CURLE_RECV_ERROR = 56,
    CURLE_PEER_FAILED_VERIFICATION = 60,
    CURLE_AGAIN = 81,
    CURLM_OK = 0,
    CURLM_CALL_MULTI_PERFORM = -1,
    CURLMSG_DONE = 1,
    CURLOPT_URL = 10002,
    CURLOPT_PROXY = 10004,
    CURLOPT_SSLVERSION = 32,
    CURLOPT_SSL_VERIFYPEER = 64,
    CURLOPT_CAINFO = 10065,
    CURLOPT_SSL_VERIFYHOST = 81,
    CURLOPT_HTTP_VERSION = 84,
    CURLOPT_NOSIGNAL = 99,
    CURLOPT_CONNECT_ONLY = 141,
    CURLOPT_CONNECT_TO = 10243,
    CURLINFO_LOCAL_IP = 0x100029,
    CURLINFO_LOCAL_PORT = 0x20002a,
    CURLINFO_ACTIVESOCKET = 0x50002c,
    CURL_SOCKET_BAD = -1,
    CURL_HTTP_VERSION_1_1 = 2,
    CURL_SSLVERSION_TLSv1_2 = 6,
};
