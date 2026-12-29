#define KENN_HF_BUILD
#include "hfshim.h"
#include "chat.h"
#include "llama-cpp.h"
#include "mtmd-helper.h"
#include "sampling.h"
#include <mutex>

struct kenn_reader {
    const int32_t * cancel = nullptr;
    bool image_first;
    llama_context_ptr ctx;
    mtmd::context_ptr vision;
    common_chat_templates_ptr templates;
    common_sampler_ptr sampler;
    mtmd::input_chunks_ptr chunks;
};

kenn_reader * kenn_reader_open(llama_model * model, const char * projector, ggml_backend_device * gpu, int threads, int context, int image_first) try {
    // mtmd's default debug logger prints user prompts to stderr.
    static std::once_flag logs;
    std::call_once(logs, [] { mtmd_helper_log_set([](ggml_log_level, const char *, void *) {}, nullptr); });
    auto r = std::make_unique<kenn_reader>();
    r->image_first = image_first != 0;
    auto params = llama_context_default_params();
    params.n_ctx = context;
    params.offload_kqv = gpu != nullptr;
    auto mp = mtmd_context_params_default();
    // Qwen3-VL uses one token per 32x32 patch. Let mtmd resize before encoding.
    if (!r->image_first) mp.image_max_tokens = 192; // 512x384 at 4:3
    if (!gpu) {
        params.abort_callback = [](void * data) {
            return is_cancel_flag_set(static_cast<kenn_reader *>(data)->cancel);
        };
        params.abort_callback_data = r.get();
        // Stopping the encoder still reports success. The abort callback must stop decoding incomplete image data.
        // mtmd asks where to split the graph, then whether to continue after
        // each split. Check between matrix products without splitting GPU work.
        mp.cb_eval = [](ggml_tensor * node, bool ask, void * data) {
            if (ask) return node->op == GGML_OP_MUL_MAT;
            return !is_cancel_flag_set(static_cast<kenn_reader *>(data)->cancel);
        };
        mp.cb_eval_user_data = r.get();
    }
    mp.device = gpu;
    mp.use_gpu = gpu != nullptr;
    if (threads > 0) {
        params.n_threads = params.n_threads_batch = mp.n_threads = threads;
    }
    r->ctx.reset(llama_init_from_model(model, params));
    if (!r->ctx) return nullptr;
    r->vision.reset(mtmd_init_from_file(projector, model, mp));
    if (!r->vision || !mtmd_support_vision(r->vision.get())) return nullptr;
    r->templates = common_chat_templates_init(model, "");
    common_params_sampling sampling;
    sampling.temp = 0;
    r->sampler.reset(common_sampler_init(model, sampling));
    if (!r->templates || !r->sampler) return nullptr;
    return r.release();
} catch (...) {
    return nullptr;
}

// Separate tokenization from evaluation so admission can charge the exact
// number of image and text tokens before any inference starts.
int kenn_reader_prepare(kenn_reader * r, const char * text, const unsigned char * image, size_t size) try {
    r->chunks.reset();
    auto vision = r->vision.get();
    common_chat_templates_inputs inputs;
    auto & msg = inputs.messages.emplace_back();
    msg.role = "user";
    msg.content = r->image_first ? std::string(mtmd_default_marker()) + text : text;
    auto decoded = mtmd_helper_bitmap_init_from_buf(vision, image, size, false, mtmd_helper_init_opt_default());
    // mtmd can fall back to video when it cannot decode a still image.
    mtmd_helper::video_ptr video(decoded.video_ctx);
    mtmd::bitmap_ptr bitmap(decoded.bitmap);
    if (!bitmap || video) return -1;
    if (!r->image_first) {
        msg.content += "\n";
        msg.content += mtmd_default_marker();
    }
    auto prompt = common_chat_templates_apply(r->templates.get(), inputs).prompt.str();
    // The template wraps our marker and any literal markers in the user text.
    const std::string marker = mtmd_default_marker();
    auto pos = r->image_first ? prompt.find(marker) : prompt.rfind(marker);
    if (pos == std::string::npos) return -3;
    auto end = pos + marker.size();
    mtmd_input_text before{prompt.data(), pos, false, true};
    mtmd_input_text after{prompt.data() + end, prompt.size() - end, false, true};
    mtmd_input_part prefix{&before, nullptr}, photo{nullptr, bitmap.get()}, suffix{&after, nullptr};
    const mtmd_input_part * parts[] = {&prefix, &photo, &suffix};
    mtmd::input_chunks_ptr chunks(mtmd_input_chunks_init());
    if (mtmd_tokenize_from_parts(vision, chunks.get(), parts, 3, true)) return -3;
    auto count = mtmd_helper_get_n_tokens(chunks.get());
    if (count >= llama_n_ctx(r->ctx.get())) return -2;
    r->chunks = std::move(chunks);
    return static_cast<int>(count);
} catch (...) {
    return -3;
}

// Return generated tokens. Reaching limit means length, otherwise stop.
int kenn_reader_run(kenn_reader * r, int limit, const int32_t * cancel, char ** output) try {
    // Go pins the flag only for this call. Both contexts outlive it.
    struct reset_cancel {
        kenn_reader * reader;
        ~reset_cancel() { reader->cancel = nullptr; }
    } reset{r};
    r->cancel = cancel;
    auto chunks = std::move(r->chunks);
    auto ctx = r->ctx.get();
    auto sampler = r->sampler.get();
    auto vocab = llama_model_get_vocab(llama_get_model(ctx));
    llama_memory_clear(llama_get_memory(ctx), true);
    common_sampler_reset(sampler);
    llama_pos pos = 0;
    if (is_cancel_flag_set(cancel) || mtmd_helper_eval_chunks(r->vision.get(), ctx, chunks.get(), 0, 0, llama_n_batch(ctx), true, &pos)) return -1;
    common_batch batch(ctx);
    std::string result;
    int count = 0;
    while (count < limit) {
        if (is_cancel_flag_set(cancel)) return -1;
        auto token = common_sampler_sample(sampler, ctx, -1);
        if (llama_vocab_is_eog(vocab, token)) break;
        common_sampler_accept(sampler, token, true);
        result += common_token_to_piece(ctx, token, false);
        if (++count == limit) break;
        batch.clear();
        batch.add(token, pos++, 0, true);
        if (llama_process(ctx, LLAMA_PROCESS_TYPE_DECODE, batch.get())) return -1;
    }
    *output = dup_cstr(result);
    return *output ? count : -1;
} catch (...) {
    return -1;
}

void kenn_reader_close(kenn_reader * reader) {
    delete reader;
}
