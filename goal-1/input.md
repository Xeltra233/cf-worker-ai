# 原始输入

帮我参考cloudflare的文档，帮我写一个向外暴露兼容complete responese anthropic gemini端点的网关，在环境变量写入cf的 account_id, api key 然后在写上向外暴露的key

## 追加输入

到时候你看看工具调用是不是都是正常的，我感觉上游应该是支持原生转发的

## 恢复开发

你继续写网关吧

## 追加输入

模型id实时从上游拉取，向下游返回只返回短名字

## 澄清输入

不是向下游返回[cf-work
        er-ai渠道] 短名字 就是直接返回短名字

## 追加问题

cf的free层级的速率是多少 每天多少tokens总量

neurons是什么

## 追加澄清

你也没说清楚这个token和ner什么的之间怎么计算啊

## 交付要求

全部搞好推送到https://github.com/Xeltra233/cf-worker-ai
