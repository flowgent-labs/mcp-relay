#define _POSIX_C_SOURCE 200809L
#include <limits.h>
#include <openssl/crypto.h>
#include <openssl/evp.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

enum { nonce_size = 12, tag_size = 16 };

static const char *dump_record(char *record, size_t size, const unsigned char *key,
                               const char *direction) {
    const char prefix[] = "\"mcp-relay-aes-gcm-v1:";
    size_t prefix_size = sizeof prefix - 1;
    if (size <= prefix_size || size > INT_MAX - 4 || record[size - 1] != '"' ||
        memcmp(record, prefix, prefix_size) != 0) {
        return "invalid encrypted record";
    }

    unsigned char *base64 = (unsigned char *)record + prefix_size;
    size_t encoded = size - prefix_size - 1;
    if (encoded % 4 == 1 || memchr(base64, '=', encoded) != NULL) {
        return "invalid base64 payload";
    }
    size_t padding = (4 - encoded % 4) % 4;
    memset(base64 + encoded, '=', padding);
    int padded = (int)(encoded + padding);
    unsigned char *payload = malloc((size_t)padded + 1);
    unsigned char *plain = malloc((size_t)padded + 1);
    EVP_CIPHER_CTX *ctx = EVP_CIPHER_CTX_new();
    const char *error = "allocate decryption buffer";
    if (payload == NULL || plain == NULL || ctx == NULL) {
        goto done;
    }

    int decoded = EVP_DecodeBlock(payload, base64, padded);
    int length = decoded - (int)padding;
    if (length < nonce_size + tag_size) {
        error = "invalid base64 payload or truncated record";
        goto done;
    }
    int ciphertext = length - nonce_size - tag_size;
    int count, final;
    if (EVP_DecryptInit_ex(ctx, EVP_aes_256_gcm(), NULL, key, payload) != 1 ||
        EVP_DecryptUpdate(ctx, NULL, &count, (const unsigned char *)direction, (int)strlen(direction)) != 1 ||
        EVP_DecryptUpdate(ctx, plain, &count, payload + nonce_size, ciphertext) != 1 ||
        EVP_CIPHER_CTX_ctrl(ctx, EVP_CTRL_GCM_SET_TAG, tag_size, payload + length - tag_size) != 1 ||
        EVP_DecryptFinal_ex(ctx, plain + count, &final) != 1) {
        error = "authentication failed (check queue key K and queue type)";
        goto done;
    }
    size_t plaintext = (size_t)(count + final);
    error = (fwrite(plain, 1, plaintext, stdout) == plaintext && fputc('\n', stdout) != EOF)
                ? NULL : "write plaintext";

done:
    EVP_CIPHER_CTX_free(ctx);
    if (plain != NULL) {
        OPENSSL_cleanse(plain, (size_t)padded + 1);
    }
    free(plain);
    free(payload);
    return error;
}

int main(int argc, char **argv) {
    if (argc != 3 || (strcmp(argv[2], "app.log") != 0 && strcmp(argv[2], "app.out") != 0)) {
        return 2;
    }
    char *input = NULL;
    size_t capacity = 0;
    ssize_t input_size = getdelim(&input, &capacity, '\0', stdin);
    unsigned char key[32];
    int has_key = input_size > 0 && !ferror(stdin) &&
                  EVP_Digest(input, (size_t)input_size, key, NULL, EVP_sha256(), NULL) == 1;
    if (input != NULL) {
        OPENSSL_cleanse(input, capacity);
        free(input);
    }
    if (!has_key) {
        fprintf(stderr, "Could not read queue key K.\n");
        return 1;
    }

    FILE *queue = fopen(argv[1], "rb");
    if (queue == NULL) {
        perror(argv[1]);
        OPENSSL_cleanse(key, sizeof key);
        return 1;
    }
    char *record = NULL;
    capacity = 0;
    size_t number = 0;
    ssize_t size;
    int status = 0;
    while ((size = getline(&record, &capacity, queue)) > 0 && record[size - 1] == '\n') {
        size_t end = (size_t)size - 1;
        if (end > 0 && record[end - 1] == '\r') {
            end--;
        }
        const char *error = dump_record(record, end, key, argv[2]);
        number++;
        if (error != NULL) {
            fprintf(stderr, "%s:%zu: %s\n", argv[1], number, error);
            status = 1;
            break;
        }
    }
    if (ferror(queue) || fflush(stdout) != 0) {
        perror("read queue or flush plaintext");
        status = 1;
    }
    free(record);
    fclose(queue);
    OPENSSL_cleanse(key, sizeof key);
    return status;
}
