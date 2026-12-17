FROM composer:2.11.3@sha256:5b2137f112f939a92788ceb5e55f54859d9dbf467a44037cf7760bdda949f365 AS composer
FROM php:8.4.27-cli-bookworm@sha256:b3e907a1108629c562c4bb313ce3449e34d49991f6bb2487913f6146f47200fe
RUN apt-get update && apt-get install -y --no-install-recommends unzip libzip-dev libpng-dev libjpeg62-turbo-dev \
    && docker-php-ext-configure gd --with-jpeg \
    && docker-php-ext-install -j4 gd ftp exif zip \
    && rm -rf /var/lib/apt/lists/*
COPY --from=composer /usr/bin/composer /usr/local/bin/composer
RUN apt-get update && apt-get install -y --no-install-recommends libmagickwand-dev \
    && curl -fsSL --retry 3 https://pecl.php.net/get/imagick-3.8.1.tgz -o /tmp/imagick.tgz \
    && echo "3a3587c0a524c17d0dad9673a160b90cd776e836838474e173b549ed864352ee  /tmp/imagick.tgz" | sha256sum --check \
    && mkdir /tmp/imagick && tar -xzf /tmp/imagick.tgz --strip-components=1 -C /tmp/imagick \
    && cd /tmp/imagick && phpize && ./configure && make -j4 && make install && docker-php-ext-enable imagick \
    && cd / && rm -rf /tmp/imagick* /var/lib/apt/lists/*
