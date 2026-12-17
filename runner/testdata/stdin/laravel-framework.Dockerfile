FROM composer:2.11.3@sha256:7300b1d7254fa3d1db0d6b30f006f7898fc768f28db6720607cb66e59566032f AS composer
FROM php:8.5.13-cli-bookworm@sha256:7594f2ba7a3bfef73dbf26d92b26d7247165a46040dc1950f015a9beb1242ccf
COPY --from=composer /usr/bin/composer /usr/local/bin/composer
RUN apt-get update && apt-get install -y --no-install-recommends libzip-dev libssl-dev libcurl4 liblzma-dev unzip && rm -rf /var/lib/apt/lists/* \
 && docker-php-ext-install -j4 zip
RUN curl -fsSL --retry 3 https://pecl.php.net/get/mongodb-2.5.10.tgz -o /tmp/ext.tgz \
 && echo '59a303f897de8cd865f0704ae35cc07ea7dec5b7f59cc674e0e4a2ca79cc4e12  /tmp/ext.tgz' | sha256sum -c - \
 && mkdir /tmp/ext && cd /tmp/ext && tar xf ../ext.tgz --strip-components=1 \
 && phpize && ./configure && make -j4 && make install && docker-php-ext-enable mongodb \
 && cd / && rm -rf /tmp/ext /tmp/ext.tgz && php --ri mongodb
RUN case "$(uname -m)" in \
    aarch64) digest=2709ec6acd3de02666d02318d436f5d68dfb7d20b025d24a12a0914aacff4bd3 ;; \
    x86_64) digest=4372a8e503a61814c565d4ccbc5f6765787944772e8969c13ba96c99cca11f75 ;; \
    *) exit 1 ;; esac \
 && curl -fsSL --retry 3 "https://fastdl.mongodb.org/linux/mongodb-linux-$(uname -m)-ubuntu2204-8.0.17.tgz" -o /tmp/mongo.tgz \
 && echo "$digest  /tmp/mongo.tgz" | sha256sum -c - \
 && tar xzf /tmp/mongo.tgz --strip-components=2 -C /usr/local/bin --wildcards '*/bin/mongod' \
 && rm /tmp/mongo.tgz && mongod --version
ENV MONGODB_URI="mongodb://127.0.0.1:27017/?directConnection=true"
