class BlogPostsController < ApplicationController
  allow_unauthenticated_access
  layout "marketing"

  def index
    @posts = t("blog_posts.posts")
  end

  def show
    @post = t("blog_posts.posts").find { it[:slug] == params[:slug] }
    head :not_found unless @post
  end
end
