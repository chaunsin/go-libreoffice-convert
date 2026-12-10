# M6 交互处理器跨项目源码调研

2026-12-10 补录 [PRD-002](../prd/prd-002-interaction-handler.md) §4.1 的选型依据。对照范围是 LibreOffice 加载阶段的密码传递、回调和失败分类，证据来自下列固定提交。

| 项目 | 加载与密码处理 | 源码 |
| --- | --- | --- |
| unoconv `0.9.0` | 将命令行密码写入 UNO 加载属性 `Password`。`loadComponentFromURL` 返回空引用时，由该分支报告通用打开失败。 | [unoconv 加载代码](https://github.com/unoconv/unoconv/blob/258e9ba61cff8d77fa809926a73a57cbdeebbb0d/unoconv#L972-L1011) |
| unoserver `7bfdcee` | 转换入口接收可选密码，并将其传给 `loadComponentFromURL`。空引用分支报告加载失败，错误附带输入路径与导入 Filter。 | [Converter.convert](https://github.com/unoconv/unoserver/blob/7bfdcee45ec65708ee1ca897c451cd3f52a61e13/src/unoserver/converter.py#L231-L291) |
| JODConverter `06b0a96` | 调用方未提供处理器时注入 `PasswordInteractionHandler`。这个处理器记录密码请求。加载失败后，任务结合请求模式与传入参数报密码相关异常。部分提供了密码且加载返回空引用的场景，会再以无密码参数加载一次，观察 LibreOffice 是否请求密码。 | [加载与失败分类](https://github.com/jodconverter/jodconverter/blob/06b0a9641098d6b155cb48fd36304ca7e9937336/jodconverter-local/src/main/java/org/jodconverter/local/task/AbstractLocalOfficeTask.java#L131-L271)、[密码异常消息](https://github.com/jodconverter/jodconverter/blob/06b0a9641098d6b155cb48fd36304ca7e9937336/jodconverter-local/src/main/java/org/jodconverter/local/task/AbstractLocalOfficeTask.java#L312-L325)、[密码请求处理器](https://github.com/jodconverter/jodconverter/blob/06b0a9641098d6b155cb48fd36304ca7e9937336/jodconverter-local/src/main/java/org/jodconverter/local/task/PasswordInteractionHandler.java#L102-L119) |

## M6 选型依据

LibreOffice 的 `MediaDescriptor` 定义了可选加载属性 `Password` 和 `InteractionHandler`。处理器通过 `handle(XInteractionRequest)` 接收运行时请求，再按请求携带的 continuation 选择应答。协议定义以项目固定的 LibreOffice Core 提交 `34554da` 为准。 [MediaDescriptor IDL](https://github.com/LibreOffice/core/blob/34554daa75201720d66f503661ab6a6ea558eb73/offapi/com/sun/star/document/MediaDescriptor.idl)、[XInteractionHandler IDL](https://github.com/LibreOffice/core/blob/34554daa75201720d66f503661ab6a6ea558eb73/udkapi/com/sun/star/task/XInteractionHandler.idl)、[XInteractionRequest IDL](https://github.com/LibreOffice/core/blob/34554daa75201720d66f503661ab6a6ea558eb73/udkapi/com/sun/star/task/XInteractionRequest.idl)

M6 采用 UNO 回调作为密码判定的主要证据。注入交互策略时，Go SDK 为当前请求导出处理器。密码策略可以应答首次密码请求，在收到 `PASSWORD_REENTER` 后中止，SDK 随后返回 `WRONG_PASSWORD`。缺少交互证据且加载错误需要进一步分类时，SDK 使用有界的 CFB 流名与 ODF manifest 探测补充证据。Word 97 加密 `.doc` 的失败分类依赖回调证据。协议往返、密码流程和容器边界的真实 LibreOffice 验证见 [M6 交付报告](m6-interaction-report.md)。
